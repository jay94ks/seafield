// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	quic "github.com/quic-go/quic-go"
	"maps"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/desired"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/vishvananda/netlink"
	"slices"
)

var errTunnelPending = errors.New("TUN dependencies or current bilateral path unavailable")

type tunnelAnchor struct {
	Key, Spec            string
	Revision, Generation uint64
}
type tunnelScope struct {
	Schema  uint8
	Network string
	// Across is the other network of a path across an open virtual bridge:
	// the two network IDs sorted, Network the lower. Empty in one network.
	Across string `json:",omitempty"`
	A, B   tunnelAnchor
}
type tunnelPath struct {
	network.PacketPeer
	route routeStamp
	scope string
}

// pathKey is one path of an instance: the peer's original owner and, for a
// path across an open virtual bridge, the network the peer is a member of
// there. A server that is a member of two networks bridged to this one has a
// path for each (virtual-bridge.md 6); every other path has across "".
type pathKey struct {
	owner  [32]byte
	across string
}

// peerPaths is owner's packet peer in a plan: its one path, or its paths
// across open virtual bridges by network ID (network.PacketPeer.Across).
func peerPaths(cluster [32]byte, paths map[pathKey]tunnelPath, owner [32]byte) (network.PacketPeer, bool) {
	var keys []pathKey
	for key := range paths {
		if key.owner == owner {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return network.PacketPeer{}, false
	}
	slices.SortFunc(keys, func(a, b pathKey) int { return strings.Compare(a.across, b.across) })
	peer := paths[keys[0]].PacketPeer
	peer.Across = nil
	for _, key := range keys {
		if key.across == "" {
			continue
		}
		if peer.Across == nil {
			peer.Across = map[[16]byte]sfcp.PathPair{}
		}
		peer.Across[network.NetworkID(cluster, key.across)] = paths[key].Path
	}
	return peer, true
}

type routeStamp struct {
	Link, MTU       int
	Source, Gateway string
}
type tunnelInstance struct {
	network      string
	r            *Runtime
	manager      *network.TunnelManager
	mu           sync.Mutex
	paths        map[pathKey]tunnelPath
	plane        *network.PacketPlane
	serving      atomic.Pointer[network.PacketPlane]
	configSource [32]byte
	// wires, limits and plan are what the serving plane was built or last
	// retargeted with: a member joining or leaving keeps the plane.
	wires        map[string][32]byte
	limits       [2]int
	plan         network.PacketPlan
	lease        network.TunnelLease
	key          string
	source       [32]byte
	lastError    error
	closed       bool
	routeReading atomic.Bool
	// acrossRefused is the view's AcrossRefused this instance last saw: it
	// is logged once when it changes and shown in the TUN observation.
	acrossRefused string
}

func tunnelFor(tunnels map[string]network.TunnelSpec, owner string) (string, network.TunnelSpec, bool) {
	for _, key := range desired.Sorted(tunnels) {
		t := tunnels[key]
		if t.Owner == owner && !t.Lifecycle.Released() {
			return key, t, true
		}
	}
	return "", network.TunnelSpec{}, false
}
func anchor(s state.State, key string) tunnelAnchor {
	o := s.Object(key)
	k, v := sha256.Sum256([]byte(key)), sha256.Sum256([]byte(o.Value))
	return tunnelAnchor{Key: hex.EncodeToString(k[:]), Spec: hex.EncodeToString(v[:]), Revision: o.Revision, Generation: o.Generation}
}
func pathScope(cluster [32]byte, v cluster.View, g tunnelView, a, b string) ([]byte, int, error) {
	ak, at, yes := tunnelFor(g.Topology.Tunnels, a)
	bk, bt, other := tunnelFor(g.Topology.Tunnels, b)
	if yes && !other {
		if peers := g.acrossPeers(a, b); len(peers) > 0 {
			return acrossScope(cluster, v, ak, at, peers[0], a, b)
		}
	}
	if !yes || !other || at.Lifecycle.Drain || bt.Lifecycle.Drain || at.Network != bt.Network {
		return nil, 0, errTunnelPending
	}
	for key, owner := range map[string]string{ak: b, bk: a} {
		peers, err := g.Topology.Peers(key)
		if err != nil {
			return nil, 0, err
		}
		found := false
		for _, peer := range peers {
			found = found || peer == owner
		}
		if !found {
			return nil, 0, errTunnelPending
		}
	}
	aa, ba := anchor(v.State, ak), anchor(v.State, bk)
	if a > b {
		aa, ba = ba, aa
	}
	n := network.NetworkID(cluster, at.Network)
	binary, err := json.Marshal(tunnelScope{Schema: 1, Network: hex.EncodeToString(n[:]), A: aa, B: ba})
	return binary, max(at.MTU, bt.MTU), err
}

// scopedPath is one path between two members: across is the network of the
// bridged member's path ("" in one network).
type scopedPath struct {
	across string
	scope  []byte
	mtu    int
}

// pathScopes are the paths a opens or accepts to b: one in a network both
// are members of, else one across each open virtual bridge b is a member
// of the other side of (a server in two networks bridged to a's has two).
func pathScopes(cluster [32]byte, v cluster.View, g tunnelView, a, b string) ([]scopedPath, error) {
	ak, at, yes := tunnelFor(g.Topology.Tunnels, a)
	_, _, other := tunnelFor(g.Topology.Tunnels, b)
	if yes && !other {
		var out []scopedPath
		for _, peer := range g.acrossPeers(a, b) {
			scope, mtu, err := acrossScope(cluster, v, ak, at, peer, a, b)
			if err != nil {
				return nil, err
			}
			out = append(out, scopedPath{across: peer.Network, scope: scope, mtu: mtu})
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	scope, mtu, err := pathScope(cluster, v, g, a, b)
	if err != nil {
		return nil, err
	}
	return []scopedPath{{scope: scope, mtu: mtu}}, nil
}

// acrossScope is the scope of a path between this server's TUN in one
// network and a member of a network an open virtual bridge links it to. Both
// sides compute the same bytes: network IDs and anchors sorted.
func acrossScope(cluster [32]byte, v cluster.View, ak string, at network.TunnelSpec, peer acrossPeer, a, b string) ([]byte, int, error) {
	if at.Lifecycle.Drain || peer.Spec.Lifecycle.Drain {
		return nil, 0, errTunnelPending
	}
	aa, ba := anchor(v.State, ak), anchor(v.State, peer.Key)
	if a > b {
		aa, ba = ba, aa
	}
	n, m := network.NetworkID(cluster, at.Network), network.NetworkID(cluster, peer.Network)
	low, high := hex.EncodeToString(n[:]), hex.EncodeToString(m[:])
	if high < low {
		low, high = high, low
	}
	binary, err := json.Marshal(tunnelScope{Schema: 1, Network: low, Across: high, A: aa, B: ba})
	return binary, max(at.MTU, peer.Spec.MTU), err
}

// localAcross are the networks bridged to this one that this server is a
// member of too. Its two Bridges are on one server, so the kernel carries
// that traffic and neither TUN routes the other (virtual-bridge.md 6, same
// server).
func (g tunnelView) localAcross(local string) map[string]bool {
	out := map[string]bool{}
	for _, peer := range g.Across {
		if peer.Owner == local {
			out[peer.Network] = true
		}
	}
	return out
}

// acrossPeers are the bridged member b's TUNs that local reaches through this
// network's TUN, in network order, never one of a network local is in too.
// b has one in each bridged network it is a member of, and each has its own
// path (pathScopes).
func (g tunnelView) acrossPeers(local, b string) []acrossPeer {
	skip := g.localAcross(local)
	var out []acrossPeer
	for _, peer := range g.Across {
		if peer.Owner == b && !skip[peer.Network] {
			out = append(out, peer)
		}
	}
	return out
}

// acrossOwners are the bridged members local opens a path to, sorted.
func (g tunnelView) acrossOwners(local string) []string {
	var out []string
	for _, peer := range g.Across {
		if peer.Owner != local && len(g.acrossPeers(local, peer.Owner)) > 0 {
			out = append(out, peer.Owner)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// acrossPrefixes are the bridged networks' prefixes local routes through
// this network's TUN.
func (g tunnelView) acrossPrefixes(local string) []netip.Prefix {
	skip := g.localAcross(local)
	var out []netip.Prefix
	for _, peer := range g.Across {
		if !skip[peer.Network] && peer.Owner != local {
			out = append(out, peer.Prefixes...)
		}
	}
	return out
}

// localPools are this member's pools of the network: the sources whose
// packets look up the TUN's own host table (server addresses and an open
// bridge's pools).
func (g tunnelView) localPools(network, owner string) []netip.Prefix {
	var pools []netip.Prefix
	for _, p := range g.Topology.Pools {
		if p.Network == network && p.Owner == owner {
			pools = append(pools, p.Prefix)
		}
	}
	return pools
}

// livePeers leaves out the members whose TUN is draining.
func livePeers(tunnels map[string]network.TunnelSpec, owners []string) []string {
	return slices.DeleteFunc(slices.Clone(owners), func(owner string) bool {
		_, spec, ok := tunnelFor(tunnels, owner)
		return !ok || spec.Lifecycle.Drain
	})
}

// tunnelPeerWait is one peer whose path is not open. The plane carries the
// peers that are open and drops packets for this one, so it is a wait for
// that peer only, never a failure of the server's other apps.
type tunnelPeerWait struct {
	peer string
	// node is the peer's server name when this server knows it (the node
	// observation names the waited servers, never an owner ID).
	node string
	err  error
}

func (e *tunnelPeerWait) Error() string { return "peer " + e.peer + ": " + e.err.Error() }
func (e *tunnelPeerWait) Unwrap() error { return e.err }

// transient: a peer's path that time alone opens: the other side has not
// opened it yet, its route is not current yet (errTunnelPending), it cannot
// be reached now, or the attempt ran out of time. A peer refused for its
// identity or policy is not one.
func (e *tunnelPeerWait) transient() bool {
	var unreachable *sfcp.PeerUnreachableError
	return errors.Is(e.err, errTunnelPending) || errors.As(e.err, &unreachable) || errors.Is(e.err, context.DeadlineExceeded)
}

// onlyPeerWaits reports whether every cause in err is one peer's path
// (tunnelPeerWait: also one the peer refused, lab B5 2026-12-07) or a server
// that cannot be reached (sfcp.PeerUnreachableError): the plane carries the
// other paths, so the pass goes on and reports it. Any other cause, also one
// joined with waits, makes it false: this server's own work key or its local
// TUN or route still stop the pass. The node observation still shows a
// refused path as a failure, not a wait (waitedPeers).
func onlyPeerWaits(err error) bool {
	switch e := err.(type) {
	case nil:
		return false
	case *tunnelPeerWait:
		return true
	case *sfcp.PeerUnreachableError:
		return true
	case interface{ Unwrap() []error }:
		causes := e.Unwrap()
		for _, cause := range causes {
			if !onlyPeerWaits(cause) {
				return false
			}
		}
		return len(causes) > 0
	}
	return onlyPeerWaits(errors.Unwrap(err))
}

// currentPeers leaves out the peers that have no current work key.
func currentPeers(owners []string, wires map[string][32]byte) []string {
	return slices.DeleteFunc(slices.Clone(owners), func(owner string) bool {
		_, ok := wires[owner]
		return !ok
	})
}

// shortOwner names a peer in a local error by the end of its owner ID.
func shortOwner(owner string) string {
	if len(owner) > 8 {
		return owner[len(owner)-8:]
	}
	return owner
}

// RouteGet is read-only and resolves the actual connection destination. An
// underlay endpoint inside an overlay route would route SFCP into itself.
func currentRoute(s *sfcp.Session, spec network.TunnelSpec, mtu int) (routeStamp, error) {
	remote, ok := s.RemoteAddr().(*net.UDPAddr)
	if !ok {
		return routeStamp{}, errTunnelPending
	}
	return routeTo(remote.AddrPort().Addr(), spec, mtu)
}

func routeTo(a netip.Addr, spec network.TunnelSpec, mtu int) (routeStamp, error) {
	a = a.Unmap()
	for _, p := range spec.Routes {
		if p.Contains(a) {
			return routeStamp{}, errors.New("SFCP underlay endpoint overlaps TUN route")
		}
	}
	routes, err := netlink.RouteGet(net.IP(a.AsSlice()))
	if err != nil || len(routes) != 1 {
		return routeStamp{}, errors.Join(err, errTunnelPending)
	}
	route := routes[0]
	link, err := netlink.LinkByIndex(route.LinkIndex)
	if err != nil || link.Attrs().Flags&net.FlagUp == 0 {
		return routeStamp{}, errors.Join(err, errTunnelPending)
	}
	limit := link.Attrs().MTU
	if route.MTU > 0 {
		limit = min(limit, route.MTU)
	}
	stamp := routeStamp{Link: route.LinkIndex, MTU: limit, Source: route.Src.String(), Gateway: route.Gw.String()}
	header := 28
	if a.Is6() {
		header = 48
	}
	// This is the minimum possible native payload cost. The negotiated CID,
	// remote limit and actual ACK-based limit are checked by PathPair as well.
	if limit < mtu+header+sfcp.PacketFrameOverhead+37 {
		return stamp, fmt.Errorf("%w: underlay MTU=%d cannot carry TUN MTU=%d", errTunnelPending, limit, mtu)
	}
	return stamp, nil
}

func admitPair(p sfcp.PathPair, a, b sfcp.PathSample) error {
	scope, err := schema.Decode[tunnelScope](a.Scope)
	if err != nil || !bytes.Equal(a.Scope, b.Scope) {
		return errTunnelPending
	}
	obs := func(s sfcp.PathSample) network.MTUObservation {
		return network.MTUObservation{From: hex.EncodeToString(s.From[:]), To: hex.EncodeToString(s.To[:]), Source: scope.A.Revision, Generation: scope.A.Generation, At: uint64(s.At), PathMTU: s.Budget.UDPBytes, Overhead: s.Budget.UDPBytes - s.Budget.IPBytes}
	}
	return network.AdmitMTU(p.MTU(), scope.A.Revision, scope.A.Generation, uint64(time.Now().UnixMilli()), 30_000, obs(a), obs(b))
}

func (t *tunnelInstance) receive(s *sfcp.Session, f sfcp.Frame) error {
	plane := t.serving.Load()
	if plane == nil {
		return errTunnelPending
	}
	peer, known := t.r.Mesh.Peer(s.Peer().Key)
	if !known || !peer.Tunnel {
		return sfcp.ErrAdmission
	}
	return plane.Receive(s, f)
}

func (t *tunnelInstance) stopPlane() error {
	// Revoke admission before joining the old IO owner. A receiver that
	// already loaded it is synchronized by PacketPlane.Receive/Stop itself.
	t.serving.Store(nil)
	if t.plane == nil {
		return nil
	}
	// Every packet of this network on this server is dropped until a new
	// plane starts: say where from (x8app 2026-12-08: a serving backend went
	// unreachable over the TUN with nothing in the log).
	_, file, line, _ := runtime.Caller(1)
	logsub.Infof(logsub.Network, "TUN %s: packet plane stopped (%s:%d)", t.network, filepath.Base(file), line)
	err := t.plane.Stop()
	t.routeReading.Store(false)
	t.plane = nil
	t.source = [32]byte{}
	t.configSource = [32]byte{}
	t.wires, t.limits, t.plan = nil, [2]int{}, network.PacketPlan{}
	return err
}

// drainOnly: every one of owner's sources in this network is draining.
func drainOnly(tunnels map[string]network.TunnelSpec, owner string) bool {
	for _, spec := range tunnels {
		if spec.Owner == owner && !spec.Lifecycle.Released() && !spec.Lifecycle.Drain {
			return false
		}
	}
	return true
}

// retainedPlan keeps the peers whose original owner is still a member under
// the same wire key: the ones that left lose admission at once.
func retainedPlan(plan network.PacketPlan, owners, wires map[string][32]byte) network.PacketPlan {
	out := plan
	out.Peers = map[[32]byte]network.PacketPeer{}
	for owner, pub := range owners {
		if peer, ok := plan.Peers[pub]; ok && peer.WireKey == wires[owner] {
			out.Peers[pub] = peer
		}
	}
	return out
}

// passDials holds the peers that did not answer in one pass, so that the pass
// waits for an absent peer once and not once for each network.
type passDials map[sfcp.Identity]error

func (d passDials) dial(peer sfcp.Identity, open func() (*sfcp.Session, error)) (*sfcp.Session, error) {
	if err, ok := d[peer]; ok {
		return nil, err
	}
	s, err := open()
	if err != nil {
		d[peer] = err
	}
	return s, err
}

// called takes the result of a call on an open session. A call that ran out of
// time or lost the connection is the peer's; a refusal is that network's alone.
func (d passDials) called(ctx context.Context, peer sfcp.Identity, err error) {
	var idle *quic.IdleTimeoutError
	var closed *quic.ApplicationError
	if err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.As(err, &idle) || errors.As(err, &closed)) {
		d[peer] = err
	}
}

func (t *tunnelInstance) Reconcile(v cluster.View, g tunnelView) error {
	return t.reconcileWith(v, g, passDials{})
}

// reconcileWith is Reconcile as one network of a pass that shares dials.
func (t *tunnelInstance) reconcileWith(v cluster.View, g tunnelView, dials passDials) (result error) {
	// Paths this pass opened: their servers' down backends are checked
	// once the plane carries them (after the lock below is released).
	var opened []string
	defer func() {
		if t.serving.Load() == nil {
			return
		}
		for _, node := range opened {
			go t.r.pathOpened(node)
		}
	}()
	t.mu.Lock()
	defer func() { t.lastError = result; t.mu.Unlock() }()
	if t.closed {
		return errTunnelPending
	}
	if g.AcrossRefused != t.acrossRefused {
		t.acrossRefused = g.AcrossRefused
		if g.AcrossRefused != "" {
			logsub.Warnf(logsub.Network, "%s: its open virtual bridges carry nothing on this server: %s", t.network, g.AcrossRefused)
		}
	}
	r := t.r
	wire, wireErr := r.localTunnelWireKey(v)
	if wireErr != nil {
		// Without a work key (isolating, removing) this server opens no
		// path, but it still retires its own drained sources: leaving a
		// network is what lets the isolation close (jay3, 2026-11-28).
		if err := t.stopPlane(); err != nil || !drainOnly(g.Topology.Tunnels, r.owner) {
			return errors.Join(fmt.Errorf("this server's work key: %w", wireErr), err)
		}
	}
	// An owner without a current work key (a member being retired, or a
	// drained one) loses admission and only its own peer waits; it never
	// stops this server's other peers or its own TUN from draining.
	wireOwners := map[string][32]byte{}
	for owner, original := range g.Owners {
		if key, err := r.tunnelWireKey(v.State, original); err == nil {
			wireOwners[owner] = key
		}
	}
	limits := g.Budgets[r.owner].Packets
	configBytes, _ := json.Marshal(struct {
		Rows           map[string]state.Object
		Wire           map[string][32]byte
		Packets, Bytes int
		Across         []acrossPeer `json:",omitempty"`
	}{g.Rows, wireOwners, limits.QueuePackets, limits.QueueBytes, g.Across})
	configSource := sha256.Sum256(configBytes)
	// An unchanged inspection may run concurrently with packet admission.
	// Changed authority/budgets revoke the old plane BEFORE native I/O. A
	// member joining or leaving (same budgets, same keys for the members that
	// stay) only revokes the members that left; the plane keeps serving.
	keep := t.plane != nil && t.plane.Retargetable() && t.limits == [2]int{limits.QueuePackets, limits.QueueBytes}
	for owner, key := range t.wires {
		if now, stays := wireOwners[owner]; keep && stays && now != key {
			keep = false
		}
	}
	if t.plane != nil && t.configSource != configSource {
		if !keep {
			if err := t.stopPlane(); err != nil {
				return err
			}
		} else {
			t.plan = retainedPlan(t.plan, g.Owners, wireOwners)
			t.plane.SetPlan(t.plan)
		}
	}
	keys := map[string]bool{}
	for _, key := range t.manager.Keys() {
		record, err := t.manager.View(key)
		if err != nil {
			return err
		}
		name, held, err := journalTunnelNetwork(record)
		if err != nil {
			return err
		}
		if held && name == t.network {
			keys[key] = true
		}
	}
	for key, spec := range g.Topology.Tunnels {
		if spec.Owner == r.owner && !spec.Lifecycle.Released() {
			keys[key] = true
		}
	}
	active := ""
	for _, key := range desired.Sorted(keys) {
		o := v.State.Object(key)
		spec, known := g.Topology.Tunnels[key]
		if o.Revision == 0 || known && spec.Owner != r.owner {
			return fmt.Errorf("unbound TUN journal %s", key)
		}
		var target *network.TunnelSpec
		if known && !spec.Lifecycle.Drain {
			if active != "" {
				return network.ErrPolicy
			}
			copy := spec
			copy.Lifecycle = schema.Lifecycle{}
			target = &copy
			active = key
		}
		budget := g.Budgets[r.owner]
		capacity := budget.Consumers
		if target != nil {
			record, recordErr := t.manager.View(key)
			known := slices.Contains(t.manager.Keys(), key)
			if known && recordErr != nil {
				return recordErr
			}
			if !known || record.State.Pending == nil && !record.State.Applied.Present || record.State.Pending != nil && record.State.Pending.Phase == reconcile.Prepared {
				raw, _ := json.Marshal(control.NativeRequest{Source: deployment.ObjectRef{Key: key, Revision: o.Revision, Generation: o.Generation}})
				reply, err := r.appCall(r.ctx, "app-native-permit", raw)
				if err != nil {
					_ = t.stopPlane()
					return fmt.Errorf("native permit for %s (spec drain=%t): %w", key, spec.Lifecycle.Drain, err)
				}
				permit, err := schema.Decode[control.NativePermit](reply.Data)
				native, _ := json.Marshal(target)
				if err != nil || permit.Source.Key != key || permit.Source.Revision != o.Revision || permit.Source.Generation != o.Generation || permit.Owner != r.Identity.Public || permit.Kind != "tunnel" || permit.Spec != sha256.Sum256(native) || permit.PacketLimits == nil || *permit.PacketLimits != budget.Packets {
					return network.ErrPolicy
				}
				capacity = permit.MaxConsumers
			}
		}
		if target != nil && (budget.Packets.QueuePackets < 1 || budget.Packets.QueueBytes < spec.MTU) {
			_ = t.stopPlane()
			return network.ErrPolicy
		}
		if capacity < 1 {
			old, err := t.manager.View(key)
			if err != nil {
				return err
			}
			capacity = old.Capacity
		}
		if target != nil && strings.HasPrefix(key, tenancy.ManagedNetworkSourcePrefix) && target.Network != tenancy.PacketNamespace("", tenancy.SystemNetwork) {
			// The committed source routes remote server addresses like pools;
			// sfc-system owns their main-table /32, so this server keeps them
			// in the TUN's own host table, looked up only from its pools.
			pools := g.localPools(target.Network, target.Owner)
			local := network.WithBridgeRoutes(network.LocalHostRoutes(*target, pools), g.acrossPrefixes(target.Owner), pools)
			target = &local
			// A journal recorded before LocalHostRoutes holds the committed
			// layout at this same revision; move it, or Desired refuses.
			if slices.Contains(t.manager.Keys(), key) {
				if _, err := t.manager.Relayout(key, o.Revision, o.Generation, local); err != nil {
					return err
				}
			}
		}
		if err := t.manager.Desired(key, o.Revision, o.Generation, target, capacity); err != nil {
			return err
		}
		if target != nil {
			continue
		}
		if t.key == key {
			if err := t.stopPlane(); err != nil {
				result = errors.Join(result, err)
			}
			t.lease = network.TunnelLease{}
			t.key = ""
		}
		record, err := t.manager.View(key)
		if err != nil {
			return err
		}
		for consumer, pin := range record.Consumers {
			if strings.HasPrefix(consumer, "ingress/") || strings.HasPrefix(consumer, "network-reference/") {
				continue
			}
			if consumer != "packet-plane" || pin.Generation != o.Generation {
				return reconcile.ErrLease
			}
			if err = t.manager.Return(network.TunnelLease{Key: key, Consumer: consumer, Pin: pin}); err != nil {
				return err
			}
		}
		ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
		err = t.manager.Step(ctx, key)
		cancel()
		if err != nil && !errors.Is(err, reconcile.ErrPending) {
			result = errors.Join(result, err)
		}
	}
	if active == "" {
		return errors.Join(result, t.stopPlane())
	}
	// The plane routes what the TUN routes: an open bridge's prefixes too.
	spec := network.WithBridgeRoutes(g.Topology.Tunnels[active], g.acrossPrefixes(r.owner), g.localPools(g.Topology.Tunnels[active].Network, g.Topology.Tunnels[active].Owner))
	owners, err := g.Topology.Peers(active)
	if err != nil {
		_ = t.stopPlane()
		return err
	}
	// A member that is leaving (Drain) opens no path: the plane drops its
	// packets, and the members that stay keep applying while it drains.
	owners = livePeers(g.Topology.Tunnels, owners)
	// The members of a network an open virtual bridge links this one to: a
	// path to each one this TUN reaches that is not already a member here.
	for _, owner := range g.acrossOwners(r.owner) {
		if !slices.Contains(owners, owner) {
			owners = append(owners, owner)
		}
	}
	slices.Sort(owners)
	// A server that is no longer a member (removed with --force, its
	// sources left stranded) has no current work key and will not get one:
	// it opens no path and is no wait, so it never holds the members that
	// stay (lab 2026-12-01: the removed jay1's sfc-system source stopped
	// every server's managed pass).
	owners = currentPeers(owners, wireOwners)
	wanted := map[[32]byte]bool{}
	for _, owner := range owners {
		wanted[g.Owners[owner]] = true
	}
	for key := range t.paths {
		if !wanted[key.owner] {
			delete(t.paths, key)
		}
	}
	plan := network.PacketPlan{WireKey: wire, Peers: map[[32]byte]network.PacketPeer{}}
	plan.Policy = g.Packets
	// One peer whose path is not open never holds the others or the local
	// TUN: the plane carries the peers that are open, drops packets for the
	// rest, and the wait is still reported until every path is open.
	var waiting error
	for _, owner := range owners {
		pub := g.Owners[owner]
		peerWire, current := wireOwners[owner]
		if current && peerWire == wire {
			return errors.Join(fmt.Errorf("peer %s shares this server's work key: %w", shortOwner(owner), sfcp.ErrAdmission), t.stopPlane())
		}
		node := ""
		if current && r.Mesh != nil {
			if p, known := r.Mesh.Peer(sfcp.Identity(peerWire)); known && lifecycle.ValidID(p.ID) {
				node = p.ID
			}
		}
		failed := func(e error) error { return &tunnelPeerWait{peer: shortOwner(owner), node: node, err: e} }
		if !current {
			waiting = errors.Join(waiting, failed(fmt.Errorf("%w: no current work key", sfcp.ErrAdmission)))
			continue
		}
		scopes, e := pathScopes(r.policy.Cluster, v, g, r.owner, owner)
		if e != nil {
			if !keep {
				_ = t.stopPlane()
			}
			waiting = errors.Join(waiting, failed(e))
			continue
		}
		// A path the peer no longer has (its bridge closed) leaves.
		for key := range t.paths {
			if key.owner == pub && !slices.ContainsFunc(scopes, func(p scopedPath) bool { return p.across == key.across }) {
				delete(t.paths, key)
			}
		}
		planned := map[pathKey]tunnelPath{}
		for _, sp := range scopes {
			scope, mtu, key := sp.scope, sp.mtu, pathKey{owner: pub, across: sp.across}
			if sp.across != "" {
				// Each path across an open bridge is its own wait: the
				// peer's other networks keep their paths.
				failed = func(e error) error {
					return &tunnelPeerWait{peer: shortOwner(owner) + " in " + sp.across, node: node, err: e}
				}
			}
			path, ok := t.paths[key]
			if ok {
				route, routeErr := currentRoute(path.Session, spec, mtu)
				if route != path.route || [32]byte(path.Session.Peer().Key) != peerWire {
					logsub.Infof(logsub.Network, "TUN %s: path to %s retired (route %v → %v, peer key changed %t)", t.network, path.Session.Peer().ID, path.route, route, [32]byte(path.Session.Peer().Key) != peerWire)
					_ = path.Session.RetirePath()
					delete(t.paths, key)
					ok = false
				}
				if routeErr != nil {
					if !keep {
						_ = t.stopPlane()
					}
					waiting = errors.Join(waiting, failed(routeErr))
					continue
				}
				ok = ok && path.scope == string(scope) && path.Session.PathCurrent(path.Path)
			}
			if !ok {
				if !keep {
					_ = t.stopPlane()
				}
				if bytes.Compare(wire[:], peerWire[:]) > 0 {
					waiting = errors.Join(waiting, failed(fmt.Errorf("%w: waiting for it to open the path", errTunnelPending)))
					continue
				}
				peer, known := r.Mesh.Peer(sfcp.Identity(peerWire))
				if !known {
					waiting = errors.Join(waiting, failed(sfcp.ErrAdmission))
					continue
				}
				ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
				host, _, e := net.SplitHostPort(peer.Endpoint)
				if e == nil {
					var addresses []netip.Addr
					if a, err := netip.ParseAddr(host); err == nil {
						addresses = []netip.Addr{a}
					} else {
						addresses, e = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
					}
					if e == nil && len(addresses) == 0 {
						e = errTunnelPending
					}
					if e == nil {
						_, e = routeTo(addresses[0], spec, mtu)
					}
				}
				if e != nil {
					cancel()
					waiting = errors.Join(waiting, failed(e))
					continue
				}
				s, e := dials.dial(sfcp.Identity(peerWire), func() (*sfcp.Session, error) { return r.Mesh.Dial(ctx, peer) })
				if e == nil {
					current, err := s.NativeRouteCurrent()
					if err != nil || !current {
						_ = s.RetirePath()
						e = errors.Join(err, errTunnelPending)
					}
				}
				var pair sfcp.PathPair
				var route routeStamp
				if e == nil {
					route, e = currentRoute(s, spec, mtu)
				}
				if e == nil {
					pair, e = s.ObservePath(ctx, scope, mtu)
					dials.called(ctx, sfcp.Identity(peerWire), e)
				}
				cancel()
				if e != nil {
					waiting = errors.Join(waiting, failed(e))
					continue
				}
				a, b := pair.Samples()
				if e = admitPair(pair, a, b); e != nil {
					waiting = errors.Join(waiting, failed(e))
					continue
				}
				path = tunnelPath{PacketPeer: network.PacketPeer{WireKey: peerWire, Session: s, Path: pair}, route: route, scope: string(scope)}
				t.paths[key] = path
				opened = append(opened, s.Peer().ID)
			}
			path.WireKey = peerWire
			planned[key] = path
		}
		if peer, ok := peerPaths(r.policy.Cluster, planned, pub); ok {
			plan.Peers[pub] = peer
		}
	}
	result = errors.Join(result, waiting)
	// An admitted operation retains its original target if a newer source
	// arrives during its native effect. The next pass processes that source.
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	err = t.manager.Step(ctx, active)
	cancel()
	if err != nil {
		_ = t.stopPlane()
		return err
	}
	if _, err = t.manager.Inspect(r.ctx, active); err != nil {
		_ = t.stopPlane()
		return err
	}
	n := g.Budgets[r.owner].Packets
	encoded := configBytes
	for _, owner := range owners {
		peer, planned := plan.Peers[g.Owners[owner]]
		if !planned {
			continue
		}
		pairs := []sfcp.PathPair{peer.Path}
		for _, id := range slices.SortedFunc(maps.Keys(peer.Across), func(x, y [16]byte) int { return bytes.Compare(x[:], y[:]) }) {
			pairs = append(pairs, peer.Across[id])
		}
		for _, pair := range pairs {
			a, b := pair.Samples()
			bits, _ := json.Marshal([]sfcp.PacketBudget{a.Budget, b.Budget})
			encoded = append(encoded, bits...)
		}
	}
	source := packetPlanSource(encoded, plan.Policy)
	if t.plane != nil && t.source == source && t.plane.Err() == nil {
		return result
	}
	if keep && t.plane != nil {
		err := t.plane.Retarget(spec, plan)
		if err == nil {
			logPacketEndpoints(t.network, t.plan.Policy, plan.Policy)
			t.source, t.configSource, t.wires, t.plan = source, configSource, wireOwners, plan
			return result
		}
		logsub.Infof(logsub.Network, "TUN %s: the packet plane cannot follow the change in place (%v); starting a new one", t.network, err)
	}
	if err = t.stopPlane(); err != nil {
		result = errors.Join(result, err)
	}
	lease, err := t.manager.AcquireContext(r.ctx, active, "packet-plane", v.State.Object(active).Generation)
	if err != nil {
		return err
	}
	t.lease, t.key = lease, active
	plane, err := network.NewPacketPlane(r.ctx, r.Identity.Public, network.NetworkID(r.policy.Cluster, spec.Network), spec, lease.IO, network.PacketLimits{QueuePackets: n.QueuePackets, QueueBytes: n.QueueBytes}, plan)
	if err != nil {
		return err
	}
	t.plane, t.source = plane, source
	t.configSource = configSource
	logsub.Infof(logsub.Network, "TUN %s: packet plane started with %d peer(s)", t.network, len(plan.Peers))
	logPacketEndpoints(t.network, t.plan.Policy, plan.Policy)
	// A new plane carries every open path from now on: the servers they
	// reach may have backends held down while it was stopped.
	for _, peer := range plan.Peers {
		if peer.Session != nil {
			opened = append(opened, peer.Session.Peer().ID)
		}
	}
	t.wires, t.limits, t.plan = wireOwners, [2]int{n.QueuePackets, n.QueueBytes}, plan
	t.serving.Store(plane)
	return result
}

// packetPlanSource is what a kept plane is compared with: the config and path
// bytes and the packet policy. The policy must be in it: a container added or
// replaced in a network this one sees only through an open bridge changes the
// policy and none of the rows (view.Rows holds only the other side's tunnel
// rows), so a plane kept for an unchanged source would refuse its address
// until something else changed.
func packetPlanSource(encoded []byte, policy network.PacketPolicy) [32]byte {
	digest := policy.Digest()
	return sha256.Sum256(append(slices.Clone(encoded), digest[:]...))
}

type TunnelObservation struct {
	PacketUsers    int
	Connections    map[string][32]byte
	TransportDrops *sfcp.PacketDropStats `json:",omitempty"`
	// AcrossRefused: carries no packets across open virtual bridges, and why.
	AcrossRefused string `json:",omitempty"`
}

func (t *tunnelInstance) Ready(key string) error { _, err := t.Observe(key); return err }

// Serving reports whether this server's TUN key carries packets at all: its
// plane is up. A local consumer (a container joining the network) needs no
// more; each peer path opens on its own and never holds the others.
func (t *tunnelInstance) Serving(key string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.plane == nil || t.key != key {
		return errors.Join(t.lastError, errTunnelPending)
	}
	return t.plane.Err()
}

// ReadyTo reports whether this server's TUN key carries packets to server
// node: its plane serves and the path to node is current. Paths to other
// servers do not count: one peer that is restarting or not open yet never
// holds traffic to the others (Jay 2026-12-03).
func (t *tunnelInstance) ReadyTo(key, node string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.plane == nil || t.key != key {
		return errors.Join(t.lastError, fmt.Errorf("%w: this server's TUN is not serving", errTunnelPending))
	}
	if err := t.plane.Err(); err != nil {
		return err
	}
	record, err := t.manager.View(key)
	if err != nil {
		return err
	}
	spec, err := network.DecodeTunnel(record.State.Applied.Spec)
	if err != nil {
		return err
	}
	for _, path := range t.paths {
		if path.Session.Peer().ID != node {
			continue
		}
		if !path.Session.PathCurrent(path.Path) {
			return fmt.Errorf("%w: the path to %s is not current", errTunnelPending, node)
		}
		route, err := currentRoute(path.Session, spec, path.Path.MTU())
		if err != nil || route != path.route {
			return errors.Join(err, fmt.Errorf("%w: the route to %s changed", errTunnelPending, node))
		}
		return nil
	}
	var open []string
	for _, path := range t.paths {
		open = append(open, path.Session.Peer().ID)
	}
	slices.Sort(open)
	return fmt.Errorf("%w: no path to %s yet in %s (paths to: %s)", errTunnelPending, node, t.network, strings.Join(open, ","))
}
func (t *tunnelInstance) Observe(key string) (TunnelObservation, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	status := TunnelObservation{Connections: map[string][32]byte{}, AcrossRefused: t.acrossRefused}
	drops := t.r.Mesh.PacketDropCounts()
	status.TransportDrops = &drops
	if t.plane != nil {
		status.PacketUsers = 1
	}
	for key, path := range t.paths {
		a, _ := path.Path.Samples()
		status.Connections[hex.EncodeToString(key.owner[:])] = sha256.Sum256(a.Budget.Connection[:])
	}
	if t.closed || t.plane == nil || t.key != key {
		return status, errors.Join(t.lastError, errTunnelPending)
	}
	if err := t.plane.Err(); err != nil {
		return status, err
	}
	record, err := t.manager.View(key)
	if err != nil {
		return status, err
	}
	spec, err := network.DecodeTunnel(record.State.Applied.Spec)
	if err != nil {
		return status, err
	}
	for _, path := range t.paths {
		peer := path.Session.Peer().ID
		if !path.Session.PathCurrent(path.Path) {
			return status, fmt.Errorf("%w: every path wanted, and the path to %s is not current", errTunnelPending, peer)
		}
		route, err := currentRoute(path.Session, spec, path.Path.MTU())
		if err != nil || route != path.route {
			return status, errors.Join(err, fmt.Errorf("%w: every path wanted, and the route to %s changed", errTunnelPending, peer))
		}
	}
	return status, nil
}

// logPacketEndpoints names the endpoint addresses a new plan adds, removes or
// gives another endpoint ID (another generation, owner or task), so a lab log
// shows when an address left this server's packet policy.
func logPacketEndpoints(name string, before, after network.PacketPolicy) {
	var added, removed, changed []netip.Addr
	for _, a := range after.Addresses() {
		was, held := before.EndpointAt(a)
		now, _ := after.EndpointAt(a)
		switch {
		case !held:
			added = append(added, a)
		case was.ID != now.ID || was.Owner != now.Owner:
			changed = append(changed, a)
		}
	}
	for _, a := range before.Addresses() {
		if _, held := after.EndpointAt(a); !held {
			removed = append(removed, a)
		}
	}
	if len(added)+len(removed)+len(changed) == 0 {
		return
	}
	logsub.Infof(logsub.Network, "TUN %s: packet endpoints now %d: added %v, removed %v, endpoint changed %v", name, len(after.Addresses()), added, removed, changed)
}
