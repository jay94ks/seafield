// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/vpnd"
	"github.com/jay94ks/seafield/internal/vpnd/packets"
	"github.com/jay94ks/seafield/internal/workload"
)

// The VPN data path on real nodes (devel/design/vpn-anchor-side.md 10). The
// entrance G (node-3) is no member of the network; the anchor candidates are
// M1 and M2 (vpnAnchorOrder). sfvd is not run: the test is sfvd, talking to
// the packet stream sfcd serves on the vpnd socket, and it plays both users
// (A and B) of the virtual app, so the path is exercised without a kernel
// container: G -> anchor -> plane -> anchor -> G.

const (
	vpnTenant   = "shop"
	vpnApp      = "vpn"
	vpnUserPool = "10.199.9.0/28"
	vpnSeatPort = 51820
	// vpnMoveBound is how long traffic may take to resume after a node's
	// cable is pulled: the transport's idle timeout (30 s) plus a margin.
	vpnMoveBound = 45 * time.Second
)

// vpnRequired makes the test fail, not skip, when CI says the environment
// exists (SFC_TEST_VPN), so a silent skip cannot pass for "the VPN works".
func vpnRequired(t *testing.T) {
	t.Helper()
	missing := ""
	switch {
	case testing.Short():
		missing = "short mode"
	case os.Geteuid() != 0:
		missing = "not root (network namespaces need root)"
	default:
		if _, err := os.Stat("/dev/net/tun"); err != nil {
			missing = "no /dev/net/tun"
		} else if _, err := exec.LookPath("nft"); err != nil {
			missing = "nft is not installed"
		}
	}
	if missing == "" {
		return
	}
	if os.Getenv("SFC_TEST_VPN") != "" {
		t.Fatalf("SFC_TEST_VPN is set but the environment cannot run it: %s", missing)
	}
	t.Skip(missing)
}

// vpnUsers is the cluster of the scenario with the addresses of users A and B.
type vpnUsers struct {
	*Cluster
	a, b netip.Addr
	wg   [2][32]byte // the WireGuard public keys of A and B
}

// vpnAnchorOrder is the node indexes of M1 and M2: an entrance takes the
// first candidate it reaches in the order of their ids.
func vpnAnchorOrder() (m1, m2 int) {
	if ServerID(2) < ServerID(1) {
		return 2, 1
	}
	return 1, 2
}

// newVPNUsers builds the cluster: node-0 for the test, node-1 and node-2 as the
// anchor candidates (members of the network), and entrances node-3 (and node-4
// with two) that are no members.
func newVPNUsers(t *testing.T, entrances int) *vpnUsers {
	t.Helper()
	vpnRequired(t)
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Second)
	t.Cleanup(cancel)
	var opts []Option
	var gateways, names []string
	names = []string{ServerID(0), ServerID(1), ServerID(2)}
	for i := 0; i < entrances; i++ {
		id := ServerID(3 + i)
		opts = append(opts, Ingress(id, ""))
		gateways, names = append(gateways, id), append(names, id)
	}
	c := NewIsolatedIDs(t, ctx, ServerIDs(len(names)), opts...)
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: vpnTenant})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant(vpnTenant)
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo(vpnTenant, tenant.AllowedNodes, names))
	for _, node := range []string{ServerID(1), ServerID(2)} {
		for _, scope := range []string{"", vpnTenant} {
			c.Change(0, "quota-"+node+scope, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: node, Capacity: workload.Resources{CPU: 2e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 8, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
		}
	}
	resources, err := c.Policy.Resources(c.State())
	if err != nil {
		t.Fatal(err)
	}
	pool := func(node, prefix string) tenancy.TUNNode {
		p := netip.MustParsePrefix(prefix)
		return tenancy.TUNNode{Node: node, Pools: []tenancy.Subnet{{ID: "pool", Prefix: p, Gateway: p.Addr().Next(), MTU: 1280}}}
	}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: vpnTenant, Name: "lan", Members: []tenancy.TUNNode{pool(ServerID(1), "10.199.1.0/24"), pool(ServerID(2), "10.199.2.0/24")}})
	c.Change(0, "vpn-app", control.PutVirtualAppAction, 0, control.VirtualAppPut{Tenant: vpnTenant, App: vpnApp, Network: "lan", Pool: vpnUserPool, Users: []string{"u-admin"}, Gateways: gateways, Anchors: []string{ServerID(1), ServerID(2)}})
	var keys [2][32]byte
	for i, cred := range []string{"ka", "kb"} {
		var wg [32]byte
		wg[0] = byte(i + 1)
		keys[i] = wg
		catalog, err = c.Policy.Catalog(c.State())
		if err != nil {
			t.Fatal(err)
		}
		admin, _ := catalog.User("u-admin")
		c.Change(0, "vpn-key-"+cred, control.AddVPNKeyAction, admin.Revision, access.VPNKeyChange{User: "u-admin", Credential: access.Credential{ID: cred, Method: access.VPNKey, PublicKey: wg, Enabled: true}})
		book, err := c.Policy.VPNAddresses(c.State())
		if err != nil {
			t.Fatal(err)
		}
		c.Change(0, "vpn-addr-"+cred, control.ReserveVPNAddressAction, book.Revision, control.VPNAddressReserve{Tenant: vpnTenant, App: vpnApp, User: "u-admin", Credential: cred, Pool: vpnUserPool})
	}
	for _, g := range gateways {
		permits, err := c.Policy.PortPermits(c.State())
		if err != nil {
			t.Fatal(err)
		}
		c.Change(0, "vpn-port-"+g, control.GrantPortPermitAction, permits.Revision, control.PortPermitChange{Tenant: vpnTenant, Node: g, Lo: vpnSeatPort, Hi: vpnSeatPort})
	}
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	seat, _ := json.Marshal(tree.RoutableValue{Kind: tree.PointUDP, Routable: &tree.RoutableRef{Kind: "ingress/vpn:v1", Resolved: "ingress/vpn:v1", Config: []byte(`{"App":"` + vpnApp + `"}`)}})
	var ops []tree.Op
	for _, g := range gateways {
		ops = append(ops, tree.Op{Op: tree.OpRoutableSet, Address: fmt.Sprintf("udp://%s:%d", g, vpnSeatPort), Value: seat})
	}
	c.Change(0, "vpn-seat", control.IngressTreeChangeAction, book.Roots[vpnTenant], control.IngressTreeChange{Scope: vpnTenant, Ops: ops})
	addrs, err := c.Policy.VPNAddresses(c.State())
	if err != nil || len(addrs.Addresses) != 2 {
		t.Fatalf("the reserved addresses: %v %v", addrs, err)
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		// what the data path said, per child node (the in-process node's log is in the test output)
		for i := 1; i < len(c.Nodes); i++ {
			for _, l := range strings.Split(c.Nodes[i].log.text(), "\n") {
				if strings.Contains(l, "vpn") || strings.Contains(l, "packet endpoints") {
					t.Logf("node-%d: %s", i, l)
				}
			}
		}
	})
	u := &vpnUsers{Cluster: c, wg: keys}
	for _, x := range addrs.Addresses {
		a := netip.MustParseAddr(x.Address)
		if x.Credential == "ka" {
			u.a = a
		} else {
			u.b = a
		}
	}
	// Both anchors must have both users in their packet policy before a test
	// moves traffic between them: a node that lags (a slow runner) refuses a
	// packet for an address it does not know yet. The line is the one the
	// plane logs when its endpoints change. A node that is still without one
	// after two minutes is a finding, and the lines it has are printed.
	for _, node := range []int{1, 2} {
		for _, addr := range []netip.Addr{u.a, u.b} {
			give := time.Now().Add(2 * time.Minute)
			for !hasEndpointLine(c.Nodes[node].log.text(), addr) {
				if time.Now().After(give) {
					for _, l := range strings.Split(c.Nodes[node].log.text(), "\n") {
						if strings.Contains(l, "packet endpoints") || strings.Contains(l, "packet plane") || strings.Contains(l, "level=WARN") || strings.Contains(l, "level=ERROR") || strings.Contains(l, " WARN ") || strings.Contains(l, " ERROR ") || strings.Contains(l, "managed") {
							t.Logf("node-%d: %s", node, l)
						}
					}
					t.Fatalf("node-%d has no packet endpoint %s two minutes after the users were reserved", node, addr)
				}
				time.Sleep(200 * time.Millisecond)
			}
		}
	}
	return u
}

// hasEndpointLine says whether a plane's log has an "endpoints now" line that
// adds addr.
func hasEndpointLine(log string, addr netip.Addr) bool {
	for _, l := range strings.Split(log, "\n") {
		if strings.Contains(l, "packet endpoints now") && strings.Contains(l, "added [") && strings.Contains(l, addr.String()) {
			return true
		}
	}
	return false
}

// vpndClient is sfvd as the test: it asks the vpnd socket of node i.
func vpndClient(c *Cluster, i int) vpnd.Client {
	path := filepath.Join(filepath.Dir(c.Nodes[i].Config.Node.ManagementSocket), "sfc", "vpnd.sock")
	return vpnd.Client{Dial: func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
}

// stream opens the packet stream of the seat on the entrance, as sfvd does.
func (u *vpnUsers) stream(t *testing.T) net.Conn { return u.streamAt(t, 3) }

// streamAt opens the packet stream of the seat on node i.
func (u *vpnUsers) streamAt(t *testing.T, i int) net.Conn {
	t.Helper()
	var conn net.Conn
	u.Wait(fmt.Sprintf("the packet stream of the seat on node-%d opens", i), func() bool {
		ctx, cancel := context.WithTimeout(u.ctx, 5*time.Second)
		defer cancel()
		var err error
		conn, err = vpndClient(u.Cluster, i).Packets(ctx, vpnSeatPort)
		return err == nil
	})
	t.Cleanup(func() { conn.Close() })
	return conn
}

func icmp(kind byte, src, dst netip.Addr, id, seq uint16, payload int) []byte {
	msg := make([]byte, 8+payload)
	msg[0] = kind
	binary.BigEndian.PutUint16(msg[4:], id)
	binary.BigEndian.PutUint16(msg[6:], seq)
	binary.BigEndian.PutUint16(msg[2:], icmpSum(msg))
	p := make([]byte, 20+len(msg))
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:], uint16(len(p)))
	p[8], p[9] = 64, 1
	copy(p[12:], src.AsSlice())
	copy(p[16:], dst.AsSlice())
	binary.BigEndian.PutUint16(p[10:], icmpSum(p[:20]))
	copy(p[20:], msg)
	return p
}

func icmpSum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// icmpOf is what a frame is: its ICMP type, ids, and addresses; ok is false
// for anything that is not an IPv4 ICMP packet.
type icmpFrame struct {
	kind     byte
	src, dst netip.Addr
	id, seq  uint16
}

func parseICMP(p []byte) (icmpFrame, bool) {
	if len(p) < 28 || p[0]>>4 != 4 || p[9] != 1 {
		return icmpFrame{}, false
	}
	s, _ := netip.AddrFromSlice(p[12:16])
	d, _ := netip.AddrFromSlice(p[16:20])
	return icmpFrame{kind: p[20], src: s, dst: d, id: binary.BigEndian.Uint16(p[24:]), seq: binary.BigEndian.Uint16(p[26:])}, true
}

// readFrames collects what comes back on conn until quiet for gap or the
// deadline passes.
func readFrames(conn net.Conn, total, gap time.Duration) []icmpFrame {
	var out []icmpFrame
	deadline := time.Now().Add(total)
	buf := make([]byte, packets.MaxPacket)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(gap))
		p, err := packets.ReadFrame(conn, buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				if len(out) > 0 {
					return out
				}
				continue
			}
			return out
		}
		if f, ok := parseICMP(p); ok {
			out = append(out, f)
		}
	}
	return out
}

var vpnSeq uint16

// reach is one echo of user a to user b that arrives at b's side of the
// stream within wait. b never answers: it only listens, so the anchor knows
// where to send b's packets only from what the entrance announced as live.
func (u *vpnUsers) reach(conn net.Conn, wait time.Duration) bool {
	vpnSeq++
	seq := vpnSeq
	if err := packets.WriteFrame(conn, icmp(8, u.a, u.b, 31, seq, 8)); err != nil {
		return false
	}
	deadline := time.Now().Add(wait)
	buf := make([]byte, packets.MaxPacket)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		p, err := packets.ReadFrame(conn, buf)
		if err != nil {
			return false
		}
		if f, ok := parseICMP(p); ok && f.kind == 8 && f.dst == u.b && f.id == 31 && f.seq == seq {
			return true
		}
	}
	return false
}

// occupy is sfvd on the entrance node i telling sfcd that the handshakes of
// the users (0 = A, 1 = B) were seen, or that they left: the entrance announces
// what is live to the anchor candidates.
func (u *vpnUsers) occupy(t *testing.T, node int, up bool, who ...int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(u.ctx, 10*time.Second)
	defer cancel()
	client := vpndClient(u.Cluster, node)
	for _, i := range who {
		addr := []netip.Addr{u.a, u.b}[i]
		if err := client.Occupy(ctx, vpnTenant, vpnApp, base64.StdEncoding.EncodeToString(u.wg[i][:]), addr.String(), up, time.Now()); err != nil {
			t.Fatalf("occupy %s on node-%d: %v", addr, node, err)
		}
	}
}

// trip sends one echo from user from to user to, answers it as the user to
// and reports whether the reply came back to from, all within wait.
func trip(conn net.Conn, from, to netip.Addr, size int, wait time.Duration) bool {
	vpnSeq++
	seq := vpnSeq
	if err := packets.WriteFrame(conn, icmp(8, from, to, 7, seq, size)); err != nil {
		return false
	}
	deadline := time.Now().Add(wait)
	buf := make([]byte, packets.MaxPacket)
	answered := false
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		p, err := packets.ReadFrame(conn, buf)
		if err != nil {
			return false
		}
		f, ok := parseICMP(p)
		switch {
		case ok && f.kind == 8 && f.dst == to && f.src == from && f.seq == seq && !answered:
			answered = true
			if packets.WriteFrame(conn, icmp(0, to, from, 7, seq, size)) != nil {
				return false
			}
		case ok && f.kind == 0 && f.dst == from && f.src == to && f.seq == seq:
			return answered
		}
	}
	return false
}

// moved lists the Raft objects whose revision differs between two states.
func moved(before, after map[string]uint64) []string {
	var out []string
	for k, v := range after {
		if before[k] != v {
			out = append(out, k)
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

func (u *vpnUsers) revisions() map[string]uint64 {
	out := map[string]uint64{}
	for k, o := range u.State().SharedObjects() {
		out[k] = o.Revision
	}
	return out
}

func TestVPNUsersReachEachOtherThroughTheAnchors(t *testing.T) {
	u := newVPNUsers(t, 1)
	m1, m2 := vpnAnchorOrder()
	conn := u.stream(t)
	client := vpndClient(u.Cluster, 3)
	u.Wait("the entrance serves the seat", func() bool {
		ctx, cancel := context.WithTimeout(u.ctx, 5*time.Second)
		defer cancel()
		a, err := client.Seats(ctx, 0)
		return err == nil && len(a.Seats) == 1 && a.Seats[0].Port == vpnSeatPort
	})

	// sfvd saw both handshakes; after this the entrance holds both live
	u.occupy(t, 3, true, 0, 1)
	// (1) both directions, once the anchors have the books
	u.Wait("A reaches B and B reaches A", func() bool {
		return trip(conn, u.a, u.b, 16, 3*time.Second) && trip(conn, u.b, u.a, 16, 3*time.Second)
	})

	// (5) steady traffic writes nothing to Raft. A node publishes its seal key
	// once after joining, so the baseline is taken after all of them have.
	u.Wait("every node published its seal key", func() bool {
		st := u.State()
		for _, n := range u.Nodes {
			if _, ok := u.Policy.NodeSealKey(st, n.Key); !ok {
				return false
			}
		}
		return true
	})
	before := u.revisions()
	for i := 0; i < 20; i++ {
		if !trip(conn, u.a, u.b, 16, 3*time.Second) {
			t.Fatalf("trip %d failed in steady state", i)
		}
	}
	if keys := moved(before, u.revisions()); len(keys) != 0 {
		t.Fatalf("traffic wrote to Raft: %v", keys)
	}

	// an unused address inside the network's pool goes to the anchor and
	// never to the egress: nothing answers, and the entrance never says it
	// has no egress for it
	for i := 0; i < 3; i++ {
		_ = packets.WriteFrame(conn, icmp(8, u.a, netip.MustParseAddr("10.199.1.200"), 9, uint16(i), 8))
	}
	if got := readFrames(conn, 2*time.Second, time.Second); len(got) != 0 {
		t.Fatalf("a packet to an unused pool address was answered: %+v", got)
	}
	if log := u.Nodes[3].log.text(); strings.Contains(log, "no egress") {
		t.Fatal("a packet to the network's own address was sent to the egress")
	}

	// a packet over the path's size: the sender gets exactly one ICMP too big
	_ = packets.WriteFrame(conn, icmp(8, u.a, u.b, 11, 1, 1400))
	big := 0
	for _, f := range readFrames(conn, 3*time.Second, time.Second) {
		if f.kind == 3 && f.dst == u.a {
			big++
		}
	}
	if big != 1 {
		t.Fatalf("a packet over the size got %d ICMP replies, want exactly 1", big)
	}

	// (2) M1's cable is pulled: traffic resumes through M2 within the bound
	u.Cut(m1)
	start := time.Now()
	for !u.reach(conn, 2*time.Second) {
		if time.Since(start) > vpnMoveBound {
			t.Fatalf("traffic did not resume within %s after M1's cable was pulled", vpnMoveBound)
		}
	}
	t.Logf("traffic resumed %s after M1's cable was pulled (bound %s)", time.Since(start).Round(time.Second), vpnMoveBound)

	// (3) it comes back: after M1 returns the entrance goes back to it. The
	// entrance's session to M1 needs its own time to be dialled again, so the
	// test asks the entrance where it is: with only its path to M2 blocked,
	// traffic goes on at once when it is on M1 and stops for the idle timeout
	// when it is still on M2.
	u.Heal(m1)
	u.Wait("traffic with M1 back", func() bool { return u.reach(conn, 2*time.Second) })
	back := time.Now()
	for {
		u.Block(3, m2)
		onM1 := u.reach(conn, 4*time.Second) && u.reach(conn, 4*time.Second)
		u.Unblock(3, m2)
		if onM1 {
			break
		}
		if time.Since(back) > 2*vpnMoveBound {
			t.Fatalf("the entrance did not return to M1 within %s of the heal", 2*vpnMoveBound)
		}
		u.Wait("traffic after the probe", func() bool { return u.reach(conn, 2*time.Second) })
		time.Sleep(5 * time.Second)
	}
	t.Logf("the entrance was back on M1 %s after the heal", time.Since(back).Round(time.Second))
	u.Heal(m2)
	u.Wait("traffic with both back", func() bool { return u.reach(conn, 2*time.Second) })

	// (4) the entrance and M2 see different current candidates for a while:
	// Block(3,1) cuts only the entrance's path to M1, so the entrance keeps
	// M1 until its idle timeout while M1 still reaches everything else.
	// Packets are sent past that timeout; at least one must be delivered, and
	// no packet may reach its user twice (never looped, never duplicated).
	u.Block(3, m1)
	seen := map[uint16]int{}
	blocked := time.Now()
	for time.Since(blocked) < vpnMoveBound+15*time.Second {
		vpnSeq++
		seq := vpnSeq
		_ = packets.WriteFrame(conn, icmp(8, u.a, u.b, 21, seq, 8))
		for _, f := range readFrames(conn, time.Second, 300*time.Millisecond) {
			if f.kind == 8 && f.dst == u.b && f.id == 21 {
				seen[f.seq]++
			}
		}
	}
	delivered := 0
	for seq, n := range seen {
		if n > 1 {
			t.Fatalf("packet %d reached its user %d times", seq, n)
		}
		delivered += n
	}
	// M2 still reaches M1 and keeps it as its current candidate, but it holds
	// B's entrance (announced to every candidate), so it delivers on the spot.
	if delivered == 0 {
		t.Fatal("no packet was delivered while the entrance's path to M1 was blocked")
	}
	t.Logf("%d packets delivered while blocked, none twice", delivered)
	u.Unblock(3, m1)

	// (6) the anchor restarts: B only listens, never speaks since. Once the
	// entrance's session to M1 is back it announces the live list again, so
	// with M2 cut A's packets still reach B through M1 within a short bound.
	if err := u.Restart(m1); err != nil {
		t.Fatal(err)
	}
	u.Wait("traffic after M1 restarted", func() bool { return u.reach(conn, 2*time.Second) })
	time.Sleep(10 * time.Second)
	u.Cut(m2)
	start = time.Now()
	u.Wait("traffic through the restarted M1 alone", func() bool { return u.reach(conn, 2*time.Second) })
	if time.Since(start) > 15*time.Second {
		t.Fatalf("the restarted anchor did not learn the listening user: %s", time.Since(start))
	}
	u.Heal(m2)
	u.Wait("traffic with both back after the restart", func() bool { return u.reach(conn, 2*time.Second) })

	// (7) revoking B's address stops traffic both ways within the bound
	u.Wait("traffic before the revoke", func() bool { return trip(conn, u.a, u.b, 16, 3*time.Second) })
	book, err := u.Policy.VPNAddresses(u.State())
	if err != nil {
		t.Fatal(err)
	}
	u.Change(0, "vpn-release-kb", control.ReleaseVPNAddressAction, book.Revision, control.VPNAddressRelease{Tenant: vpnTenant, App: vpnApp, User: "u-admin", Credential: "kb"})
	start = time.Now()
	u.Wait("traffic to B stops", func() bool { return !trip(conn, u.a, u.b, 16, 2*time.Second) })
	if time.Since(start) > 30*time.Second {
		t.Fatalf("revoked address still reachable for %s", time.Since(start))
	}
	if trip(conn, u.b, u.a, 16, 2*time.Second) {
		t.Fatal("a revoked address can still send")
	}
}

// sniff reads frames from conn for total (quiet for gap) and counts the echo
// requests for dst with the given id by sequence number.
func sniff(conn net.Conn, dst netip.Addr, id uint16, total time.Duration) map[uint16]int {
	seen := map[uint16]int{}
	for _, f := range readFrames(conn, total, 300*time.Millisecond) {
		if f.kind == 8 && f.dst == dst && f.id == id {
			seen[f.seq]++
		}
	}
	return seen
}

// A sends on its entrance G1, B listens on another entrance G2. The anchors
// know B only from G2's announcements, which go to every candidate.
func TestVPNUsersOnTwoEntrances(t *testing.T) {
	u := newVPNUsers(t, 2)
	m1, _ := vpnAnchorOrder()
	sA, sB := u.streamAt(t, 3), u.streamAt(t, 4)
	u.occupy(t, 3, true, 0)
	u.occupy(t, 4, true, 1)

	// send puts one echo of A on G1's stream and reports whether it came out
	// of the stream of the entrance that holds B, within wait, and how often.
	send := func(from net.Conn, to net.Conn, wait time.Duration) int {
		vpnSeq++
		seq := vpnSeq
		if err := packets.WriteFrame(from, icmp(8, u.a, u.b, 41, seq, 8)); err != nil {
			return 0
		}
		return sniff(to, u.b, 41, wait)[seq]
	}
	u.Wait("A reaches B on another entrance", func() bool { return send(sA, sB, 2*time.Second) == 1 })

	// G1 loses M1 only: G1 moves to M2 after the idle timeout, and M2 holds
	// B's entrance although B never spoke. At least one packet is delivered
	// and none twice.
	u.Block(3, m1)
	seen := map[uint16]int{}
	start := time.Now()
	for time.Since(start) < vpnMoveBound+15*time.Second {
		vpnSeq++
		seq := vpnSeq
		_ = packets.WriteFrame(sA, icmp(8, u.a, u.b, 42, seq, 8))
		for q, n := range sniff(sB, u.b, 42, time.Second) {
			seen[q] += n
		}
	}
	delivered := 0
	for seq, n := range seen {
		if n > 1 {
			t.Fatalf("packet %d reached B %d times", seq, n)
		}
		delivered += n
	}
	if delivered == 0 {
		t.Fatal("nothing was delivered to B on the other entrance while G1 was cut from M1")
	}
	t.Logf("%d packets delivered to B, none twice", delivered)
	u.Unblock(3, m1)
	u.Wait("A reaches B after the heal", func() bool { return send(sA, sB, 2*time.Second) == 1 })

	// B moves: its handshake is seen on G1 now (a newer one than G2's). From
	// then on its packets go to G1's stream and not to G2's, though G2 has not
	// said B left.
	time.Sleep(time.Second)
	u.occupy(t, 3, true, 1)
	u.Wait("B's packets come out on G1 only", func() bool {
		vpnSeq++
		seq := vpnSeq
		_ = packets.WriteFrame(sA, icmp(8, u.a, u.b, 43, seq, 8))
		onG1 := sniff(sA, u.b, 43, time.Second)[seq]
		onG2 := sniff(sB, u.b, 43, time.Second)[seq]
		return onG1 == 1 && onG2 == 0
	})
	for i := 0; i < 5; i++ {
		vpnSeq++
		seq := vpnSeq
		_ = packets.WriteFrame(sA, icmp(8, u.a, u.b, 44, seq, 8))
		if n := sniff(sB, u.b, 44, time.Second)[seq]; n != 0 {
			t.Fatal("a packet for B that moved to G1 still came out on G2")
		}
	}
	// and B goes back to G2 and then again to G1 while it only listens: each
	// move is a newer handshake on the entrance it arrived at
	time.Sleep(time.Second)
	u.occupy(t, 4, true, 1)
	u.Wait("B's packets come out on G2 after it came back", func() bool {
		vpnSeq++
		seq := vpnSeq
		_ = packets.WriteFrame(sA, icmp(8, u.a, u.b, 46, seq, 8))
		return sniff(sB, u.b, 46, time.Second)[seq] == 1 && sniff(sA, u.b, 46, 300*time.Millisecond)[seq] == 0
	})
	time.Sleep(time.Second)
	u.occupy(t, 3, true, 1)
	u.Wait("B's packets come out on G1 again", func() bool {
		vpnSeq++
		seq := vpnSeq
		_ = packets.WriteFrame(sA, icmp(8, u.a, u.b, 47, seq, 8))
		return sniff(sA, u.b, 47, time.Second)[seq] == 1 && sniff(sB, u.b, 47, 300*time.Millisecond)[seq] == 0
	})
	// and G2 saying B left changes nothing for B on G1
	u.occupy(t, 4, false, 1)
	u.Wait("B still on G1 after G2 let go", func() bool {
		vpnSeq++
		seq := vpnSeq
		_ = packets.WriteFrame(sA, icmp(8, u.a, u.b, 45, seq, 8))
		return sniff(sA, u.b, 45, time.Second)[seq] == 1
	})
}
