// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/vpnd/carrier"
	"github.com/jay94ks/seafield/internal/vpnforward"
)

// vpnSnapshot is what the VPN data path knows of the committed books: one
// value, replaced whole when the books change and never edited. Nothing in it
// is written to Raft.
type vpnSnapshot struct {
	rules *vpnforward.StateRules
	// candidates are the committed anchor candidates of each app (node IDs, in
	// the committed order) and keyOf the key each member is seen under now.
	candidates map[[32]byte][]string
	keyOf      map[string]sfcp.Identity
	// pools are the address ranges of each app's network and of the networks
	// bridged to it (open bridges), by the committed definitions: an address
	// inside is the apps's own and never goes out, whether or not an endpoint
	// holds it now.
	pools map[[32]byte][]netip.Prefix
}

// vpnMarks identify the committed objects of the books the snapshot is made
// of (state.ObjectsMark). Comparing them costs a few tree seeks; the books are
// decoded and verified only when one of them moved.
type vpnMarks struct{ apps, addresses, tree, ports, members, resources state.ObjectsMark }

// vpnNode is the node's VPN data path: the dispatcher of its IngressVPN
// datagrams, the anchor side, and (with ingress) the carrier of sfvd streams.
// Every judgement reads the one snapshot, so the entrance, the anchor and the
// plane cannot disagree about the committed state.
type vpnNode struct {
	r       *Runtime
	mu      sync.Mutex
	marks   vpnMarks
	idle    bool // no virtual app, and none in the last snapshot: only the apps book is watched
	release []func()
	hub     *vpnHub
	snap    atomic.Pointer[vpnSnapshot]
	disp    *vpnforward.Dispatcher
	anchor  *vpnforward.Anchor
	carrier *carrier.Carrier
	// occ is what sfvd reports as live on this node's seats; the announcer
	// tells the anchor (vpn_announce.go).
	occ       *vpnOccupancy
	announcer *vpnAnnouncer
}

// vpnRules is Rules and DownRules over the current snapshot. Before the first
// snapshot (or when the books have no such app) everything is refused.
type vpnRules struct{ n *vpnNode }

func (v vpnRules) Entrance(app [32]byte, key sfcp.Identity) string {
	if s := v.n.snap.Load(); s != nil && s.rules != nil {
		return s.rules.Entrance(app, key)
	}
	return "the committed books are not read yet"
}

func (v vpnRules) Owns(app [32]byte, addr netip.Addr) bool {
	s := v.n.snap.Load()
	return s != nil && s.rules != nil && s.rules.Owns(app, addr)
}

func (v vpnRules) Candidate(app [32]byte, node sfcp.Identity) bool {
	s := v.n.snap.Load()
	return s != nil && s.rules != nil && s.rules.Candidate(app, node)
}

var (
	_ vpnforward.Rules     = vpnRules{}
	_ vpnforward.DownRules = vpnRules{}
)

// newVPNNode wires the pieces; the transport's handler and the carrier are
// attached by the runtime.
func newVPNNode(r *Runtime, hub *vpnHub) *vpnNode {
	n := &vpnNode{r: r, hub: hub, occ: &vpnOccupancy{}}
	rules := vpnRules{n}
	n.disp = vpnforward.NewDispatcher(rules)
	self := sfcp.Identity{}
	if r.Mesh != nil {
		self = r.Mesh.LocalKey()
	}
	link := vpnforward.LocalLink{Self: self, Out: r.Mesh, D: n.disp}
	n.anchor = vpnforward.NewAnchor(self, rules, hub, link)
	n.disp.SetAnchor(n.anchor)
	hub.SetAnchor(n.anchor)
	return n
}

// Update reads the committed state into a new snapshot, only when one of the
// books it is made of moved (their object marks differ). With no virtual app
// in the books and none in the last snapshot only the virtual apps book is
// watched, so a node that has none pays almost nothing per change. A failed
// read keeps the old snapshot (a refusal is better than a guess, but not a
// hole in every connection that already works) and says why once per change.
func (n *vpnNode) Update(s state.State) {
	p := n.r.controlPolicy
	appsMark := s.ObjectsMark(control.VirtualAppsKey)
	n.mu.Lock()
	idle := n.idle && n.marks.apps == appsMark
	same := n.snap.Load() != nil && !n.idle && n.marks.apps == appsMark && n.marks == (vpnMarks{appsMark, s.ObjectsMark(control.VPNAddressesKey), s.ObjectsMark(control.IngressTreeKey), s.ObjectsMark(control.PortPermitsKey), s.ObjectsMark(control.MembersKey), s.ObjectsMark(control.ResourcesKey)})
	n.mu.Unlock()
	if idle || same {
		return
	}
	apps, err := p.VirtualApps(s)
	if err != nil {
		logsub.Changed(logsub.Network, "vpn/snapshot", "vpn: the committed books could not be read, so the data path keeps its last view: %v", err)
		return
	}
	if old := n.snap.Load(); len(apps.Apps) == 0 && (old == nil || len(old.candidates) == 0) {
		n.mu.Lock()
		n.idle, n.marks = true, vpnMarks{apps: appsMark}
		n.mu.Unlock()
		logsub.ClearChanged(logsub.Network, "vpn/snapshot")
		return
	}
	marks := vpnMarks{appsMark, s.ObjectsMark(control.VPNAddressesKey), s.ObjectsMark(control.IngressTreeKey), s.ObjectsMark(control.PortPermitsKey), s.ObjectsMark(control.MembersKey), s.ObjectsMark(control.ResourcesKey)}
	snap, err := n.read(s, apps)
	if err != nil {
		logsub.Changed(logsub.Network, "vpn/snapshot", "vpn: the committed books could not be read, so the data path keeps its last view: %v", err)
		return
	}
	logsub.ClearChanged(logsub.Network, "vpn/snapshot")
	n.mu.Lock()
	n.idle, n.marks = false, marks
	n.mu.Unlock()
	n.snap.Store(snap)
	if n.announcer != nil {
		n.announcer.kick() // the anchor candidates or the entrances may have changed
	}
}

func (n *vpnNode) read(s state.State, apps control.VirtualApps) (*vpnSnapshot, error) {
	p := n.r.controlPolicy
	addresses, err := p.VPNAddresses(s)
	if err != nil {
		return nil, err
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, err
	}
	ports, err := p.PortPermits(s)
	if err != nil {
		return nil, err
	}
	dir, err := p.Members(s)
	if err != nil {
		return nil, err
	}
	resources, err := p.Resources(s)
	if err != nil {
		return nil, err
	}
	keyOf := map[string]sfcp.Identity{}
	byKey := map[sfcp.Identity]string{}
	for _, entry := range dir.Entries {
		key, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil {
			continue
		}
		keyOf[entry.Peer.ID] = sfcp.Identity(key)
		byKey[sfcp.Identity(key)] = entry.Peer.ID
	}
	snap := &vpnSnapshot{keyOf: keyOf, candidates: map[[32]byte][]string{}, pools: map[[32]byte][]netip.Prefix{}}
	snap.rules = vpnforward.NewStateRules(vpnforward.Committed{
		Tree: book.Tree, Ports: ports, Apps: apps, Addresses: addresses,
		NodeOf: func(k sfcp.Identity) (string, bool) { id, ok := byKey[k]; return id, ok },
	})
	for _, a := range apps.Apps {
		id := vpnforward.AppID(a.Tenant, a.App)
		snap.candidates[id] = append([]string(nil), a.Anchors...)
		snap.pools[id] = resources.Networks.PoolsReachedFrom(tenancy.BridgeEnd{Tenant: a.Tenant, Network: a.Network})
	}
	return snap, nil
}

// vpnPaths is carrier.Paths: where a user's packet goes now, by this node's
// own view of the committed books and of its sessions.
type vpnPaths struct{ n *vpnNode }

// Anchor is the node that injects app's traffic now: the first committed
// candidate this node can reach (itself included), by the one rule the
// plane's plan uses too.
func (p vpnPaths) Anchor(app [32]byte) (sfcp.Identity, bool) {
	return anchorOf(p.n.snap.Load(), app, p.n.r.selfNodeID(), p.n.r.Mesh.LocalKey(), p.n.r.canSendIngressVPN)
}

// anchorOf is the entrance's choice: the first committed candidate of app
// that this node reaches, itself included (vpnforward.Current, the rule the
// plane's plan uses too). connected says whether there is a live session to a
// key. A nil snapshot, an app that is gone or a candidate list that is empty
// give none.
func anchorOf(s *vpnSnapshot, app [32]byte, self string, local sfcp.Identity, connected func(sfcp.Identity) bool) (sfcp.Identity, bool) {
	if s == nil {
		return sfcp.Identity{}, false
	}
	node, ok := vpnforward.Current(s.candidates[app], self, func(node string) bool {
		k, known := s.keyOf[node]
		return known && connected(k)
	})
	if !ok {
		return sfcp.Identity{}, false
	}
	if node == self {
		return local, true
	}
	k, known := s.keyOf[node]
	return k, known
}

// Referenced is read from the committed definitions, by address range: every
// address inside the pools of the app's network (or of one an open bridge links
// to) is its own, even when no endpoint holds it now, so an unused internal
// address is never sent to the egress. It does not need a plane on this node:
// an entrance that is no member of the network works the same.
func (p vpnPaths) Referenced(app [32]byte, dst netip.Addr) bool {
	s := p.n.snap.Load()
	if s == nil {
		return false
	}
	dst = dst.Unmap()
	for _, prefix := range s.pools[app] {
		if prefix.Contains(dst) {
			return true
		}
	}
	return false
}

func (p vpnPaths) Owns(app [32]byte, dst netip.Addr) bool {
	return vpnRules{p.n}.Owns(app, dst)
}

var _ carrier.Paths = vpnPaths{}

// vpnSeats is carrier.Seats over the seats this node's ingress serves.
type vpnSeats struct{ r *Runtime }

func (s vpnSeats) App(port uint16) ([32]byte, bool) {
	if s.r.ingress == nil {
		return [32]byte{}, false
	}
	list, _ := s.r.ingress.VPNSeats()
	for _, seat := range list {
		if seat.Port == port {
			return vpnforward.AppID(seat.Tenant, seat.App), true
		}
	}
	return [32]byte{}, false
}

var _ carrier.Seats = vpnSeats{}

// attach registers the node's handlers: the datagram handler, the end of a
// session (the entrance's remembered addresses go with it) and, on a node
// with ingress, the carrier. Close gives the registrations back, so a runtime
// started again on the same transport can take them.
func (n *vpnNode) attach() error {
	r := n.r
	release, err := r.Mesh.OnIngressVPN(n.disp.Handle)
	if err != nil {
		return fmt.Errorf("the transport already has an IngressVPN handler: %w", err)
	}
	n.release = append(n.release, release, r.Mesh.OnPeerLost(func(p sfcp.Peer) { n.anchor.Forget(sfcp.Identity(p.Key)) }))
	if r.ingress != nil {
		link := vpnforward.LocalLink{Self: r.Mesh.LocalKey(), Out: r.Mesh, D: n.disp}
		n.carrier = &carrier.Carrier{Seats: vpnSeats{r}, Paths: vpnPaths{n}, Fwd: vpnforward.NewEntrance(link)}
		n.disp.SetSink(n.carrier)
		n.announcer = newVPNAnnouncer(n, r.ctx)
		n.occ.changed = n.announcer.kick
		n.release = append(n.release, n.announcer.stop)
		r.Mesh.OnPeerConnected(n.announcer.peerBack)
		n.release = append(n.release, r.Mesh.OnPeerLost(n.announcer.peerGone))
		r.wg.Add(1)
		go func() { defer r.wg.Done(); n.announcer.run() }()
	}
	r.wg.Add(1)
	go func() { defer r.wg.Done(); n.follow() }()
	return nil
}

// follow reads the committed books into the snapshot whenever they change, on
// every node: a candidate that has no tunnel or ingress still judges packets.
func (n *vpnNode) follow() {
	r := n.r
	for {
		ch := r.Engine().Changes()
		if ch == nil {
			select {
			case <-r.ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}
		if view, err := r.Engine().Read(r.ctx, false); err == nil {
			n.Update(view.State)
		}
		select {
		case <-r.ctx.Done():
			return
		case <-ch:
		}
	}
}

// Close gives back what attach registered.
func (n *vpnNode) Close() {
	for _, f := range n.release {
		f()
	}
	n.release = nil
}

// canSendIngressVPN says whether an Up datagram can go to key now: a direct
// session that supports it, not a peer reached only through a relay.
func (r *Runtime) canSendIngressVPN(key sfcp.Identity) bool {
	return r.Mesh.CanSendIngressVPN(key, sfcp.IngressVPNUp)
}

// serveVPNLive answers the live lists entrances send (purpose 48) with this
// node's anchor side. Before the books are read, or without a data path, it
// says "not ready" and the entrance asks again; a sender that is no entrance
// of the app is refused.
func (r *Runtime) serveVPNLive() error {
	return r.Mesh.OnVPNLive(func(_ context.Context, s *sfcp.Session, app [32]byte, list []byte) (uint8, error) {
		n := r.vpnData.Load()
		if n == nil || n.snap.Load() == nil {
			return sfcp.LiveNotReady, nil
		}
		err := n.anchor.HandleLive(s.Peer().Key, app, list)
		if errors.Is(err, vpnforward.ErrLiveLagging) {
			return sfcp.LiveNotReady, nil // this node's books are behind: ask again
		}
		if err != nil {
			return 0, err
		}
		return sfcp.LiveTaken, nil
	})
}

// sendLive tells the anchor candidate to the live list of an app: this node's
// own anchor side directly, any other candidate over a VPNLive stream.
func (n *vpnNode) sendLive(ctx context.Context, to sfcp.Identity, app [32]byte, list []byte) (uint8, error) {
	r := n.r
	if to == r.Mesh.LocalKey() {
		if n.snap.Load() == nil {
			return sfcp.LiveNotReady, nil
		}
		err := n.anchor.HandleLiveLocal(to, app, list)
		if errors.Is(err, vpnforward.ErrLiveLagging) {
			return sfcp.LiveNotReady, nil
		}
		if err != nil {
			return 0, err
		}
		return sfcp.LiveTaken, nil
	}
	peer, ok := r.Mesh.Peer(to)
	if !ok || !peer.Member {
		return 0, errors.New("the candidate is not a member this node knows")
	}
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return 0, err
	}
	return session.CallVPNLive(ctx, app, list)
}
