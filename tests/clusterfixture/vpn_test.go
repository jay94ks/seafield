// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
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
// M1 (node-1) and M2 (node-2). sfvd is not run: the test is sfvd, talking to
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
}

func newVPNUsers(t *testing.T) *vpnUsers {
	t.Helper()
	vpnRequired(t)
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Second)
	t.Cleanup(cancel)
	c := NewIsolated(t, ctx, 4, Ingress("node-3", ""))
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: vpnTenant})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant(vpnTenant)
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo(vpnTenant, tenant.AllowedNodes, []string{"node-0", "node-1", "node-2", "node-3"}))
	for _, node := range []string{"node-1", "node-2"} {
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
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: vpnTenant, Name: "lan", Members: []tenancy.TUNNode{pool("node-1", "10.199.1.0/24"), pool("node-2", "10.199.2.0/24")}})
	c.Change(0, "vpn-app", control.PutVirtualAppAction, 0, control.VirtualAppPut{Tenant: vpnTenant, App: vpnApp, Network: "lan", Pool: vpnUserPool, Users: []string{"u-admin"}, Gateways: []string{"node-3"}, Anchors: []string{"node-1", "node-2"}})
	for i, cred := range []string{"ka", "kb"} {
		var wg [32]byte
		wg[0] = byte(i + 1)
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
	c.Change(0, "vpn-port", control.GrantPortPermitAction, 0, control.PortPermitChange{Tenant: vpnTenant, Node: "node-3", Lo: vpnSeatPort, Hi: vpnSeatPort})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	seat, _ := json.Marshal(tree.RoutableValue{Kind: tree.PointUDP, Routable: &tree.RoutableRef{Kind: "ingress/vpn:v1", Resolved: "ingress/vpn:v1", Config: []byte(`{"App":"` + vpnApp + `"}`)}})
	c.Change(0, "vpn-seat", control.IngressTreeChangeAction, book.Roots[vpnTenant], control.IngressTreeChange{Scope: vpnTenant, Ops: []tree.Op{{Op: tree.OpRoutableSet, Address: fmt.Sprintf("udp://node-3:%d", vpnSeatPort), Value: seat}}})
	addrs, err := c.Policy.VPNAddresses(c.State())
	if err != nil || len(addrs.Addresses) != 2 {
		t.Fatalf("the reserved addresses: %v %v", addrs, err)
	}
	u := &vpnUsers{Cluster: c}
	for _, x := range addrs.Addresses {
		a := netip.MustParseAddr(x.Address)
		if x.Credential == "ka" {
			u.a = a
		} else {
			u.b = a
		}
	}
	return u
}

// vpndClient is sfvd as the test: it asks the vpnd socket of node i.
func vpndClient(c *Cluster, i int) vpnd.Client {
	path := filepath.Join(filepath.Dir(c.Nodes[i].Config.Node.ManagementSocket), "sfc", "vpnd.sock")
	return vpnd.Client{Dial: func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
}

// stream opens the packet stream of the seat on the entrance, as sfvd does.
func (u *vpnUsers) stream(t *testing.T) net.Conn {
	t.Helper()
	var conn net.Conn
	u.Wait("the packet stream of the seat opens", func() bool {
		ctx, cancel := context.WithTimeout(u.ctx, 5*time.Second)
		defer cancel()
		var err error
		conn, err = vpndClient(u.Cluster, 3).Packets(ctx, vpnSeatPort)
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

// hello is each user speaking once, as a WireGuard peer does with its
// keepalive: the anchor that now serves them learns the entrance to answer on.
func hello(conn net.Conn, a, b netip.Addr) {
	for _, from := range [][2]netip.Addr{{a, b}, {b, a}} {
		_ = packets.WriteFrame(conn, icmp(8, from[0], from[1], 3, 1, 0))
	}
	_ = readFrames(conn, time.Second, 300*time.Millisecond)
}

// settle is hello and then one round trip of A to B, within wait.
func (u *vpnUsers) settle(conn net.Conn, wait time.Duration) bool {
	hello(conn, u.a, u.b)
	return trip(conn, u.a, u.b, 16, wait)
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
	u := newVPNUsers(t)
	conn := u.stream(t)
	client := vpndClient(u.Cluster, 3)
	u.Wait("the entrance serves the seat", func() bool {
		ctx, cancel := context.WithTimeout(u.ctx, 5*time.Second)
		defer cancel()
		a, err := client.Seats(ctx, 0)
		return err == nil && len(a.Seats) == 1 && a.Seats[0].Port == vpnSeatPort
	})

	// (1) both directions, once the anchors have the books
	u.Wait("A reaches B and B reaches A", func() bool {
		hello(conn, u.a, u.b)
		return trip(conn, u.a, u.b, 16, 3*time.Second) && trip(conn, u.b, u.a, 16, 3*time.Second)
	})

	// (5) steady traffic writes nothing to Raft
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
	u.Cut(1)
	start := time.Now()
	for !u.settle(conn, 2*time.Second) {
		if time.Since(start) > vpnMoveBound {
			t.Fatalf("traffic did not resume within %s after M1's cable was pulled", vpnMoveBound)
		}
	}
	t.Logf("traffic resumed %s after M1's cable was pulled (bound %s)", time.Since(start).Round(time.Second), vpnMoveBound)

	// (3) it comes back: after M1 returns, cutting M2 does not stop traffic
	// for long, which means the entrance is on M1 again
	u.Heal(1)
	u.Wait("traffic with M1 back", func() bool { return u.settle(conn, 2*time.Second) })
	time.Sleep(10 * time.Second)
	u.Cut(2)
	start = time.Now()
	u.Wait("traffic with M2 cut", func() bool { return u.settle(conn, 2*time.Second) })
	t.Logf("with M2 cut, traffic continued after %s", time.Since(start).Round(time.Second))
	if time.Since(start) > 15*time.Second {
		t.Fatalf("the entrance did not return to M1: %s", time.Since(start))
	}
	u.Heal(2)
	u.Wait("traffic with both back", func() bool { return u.settle(conn, 2*time.Second) })

	// (4) the entrance and M2 see different current candidates for a while:
	// Block(3,1) cuts only the entrance's path to M1, so the entrance keeps
	// M1 until its idle timeout while M1 still reaches everything else.
	// Packets are sent past that timeout; at least one must be delivered, and
	// no packet may reach its user twice (never looped, never duplicated).
	u.Block(3, 1)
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
	if delivered == 0 {
		t.Fatal("no packet was delivered while the entrance's path to M1 was blocked")
	}
	t.Logf("%d packets delivered while blocked, none twice", delivered)
	u.Unblock(3, 1)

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
