// SPDX-License-Identifier: Apache-2.0

// Package vpnforward is the node side of the VPN data path between the
// entrance G, where the user's WireGuard peer lives, and the anchor M, which
// puts the user's packets on the network plane (devel/design/sfvd-state-model.md,
// next-version/vpn-step2.md). The packets travel as sfcp.IngressVPN datagrams.
//
// Nothing here is stored. What may forward comes from committed state through
// Rules, asked for every packet, so a revoked permit stops the next packet and
// no session has to be found and closed. What the anchor remembers about where
// an address last came from is live and is dropped when that entrance's
// session closes.
package vpnforward

import (
	"errors"
	"fmt"
	"net/netip"
	"sync"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Reasons are fixed texts: they are logged and counted, never built from
// packet or key bytes.
const (
	ReasonNotEntrance = "the sender is not an entrance of the virtual app with a port permit"
	ReasonBadPacket   = "the datagram is not a whole IP packet"
	ReasonForeignSrc  = "the source address is not a reserved address of the virtual app"
	ReasonNoEntrance  = "no entrance is known for the destination address"
	ReasonInject      = "the network plane could not take the packet"
	ReasonNoPlane     = "the virtual app has no running packet plane on this node: its users' packets are dropped"
	ReasonPolicy      = "the network plane's policy refused the packet (source or destination not allowed for the app, no current path to an anchor candidate, or larger than the network's size): dropped"
	ReasonKind        = "the datagram kind does not fit this direction"
)

// Rules is what the anchor reads from committed state.
type Rules interface {
	// Entrance returns "" when node may forward packets of app: it is placed
	// as an entrance of the virtual app and holds the port-range permit of
	// its seat. Losing either one makes the next call return a reason.
	Entrance(app [32]byte, node sfcp.Identity) string
	// Owns reports whether addr is a reserved address of a user of app.
	Owns(app [32]byte, addr netip.Addr) bool
}

// Injector puts a user's packet on the network plane as the endpoint that owns
// the source address.
type Injector interface {
	Inject(app [32]byte, src netip.Addr, packet []byte) error
}

// InjectRefused is an Injector error that carries one of the fixed reasons
// (never packet bytes, addresses or keys), so the anchor can log why.
type InjectRefused struct{ Why string }

func (e *InjectRefused) Error() string { return e.Why }

// injectReasonOf is the fixed reason an injection failed for.
func injectReasonOf(err error) string {
	var r *InjectRefused
	if errors.As(err, &r) {
		return r.Why
	}
	return ReasonInject
}

// Link sends datagrams; *sfcp.Transport is one.
type Link interface {
	SendIngressVPN(to sfcp.Identity, kind uint8, app [32]byte, packet []byte) error
}

// maxRemembered bounds the live map of addresses and their entrances.
const maxRemembered = 1 << 16

type through struct {
	app  [32]byte
	addr netip.Addr
}

// Anchor is the receiving side on node M.
type Anchor struct {
	self  sfcp.Identity // this node: an entrance that is this node needs no permit
	rules Rules
	inj   Injector
	link  Link

	mu   sync.Mutex
	from map[through]sfcp.Identity // the entrance an address last came through

	stats Stats
}

// Stats counts drops by reason. No packet bytes or identities.
type Stats struct {
	mu                                                                      sync.Mutex
	Forwarded, NotEntrance, BadPacket, ForeignSrc, NoEntrance, Inject, Kind uint64
}

// NewAnchor returns the receiving side.
func NewAnchor(self sfcp.Identity, r Rules, inj Injector, link Link) *Anchor {
	return &Anchor{self: self, rules: r, inj: inj, link: link, from: map[through]sfcp.Identity{}}
}

// Counts returns a copy of the counters.
func (a *Anchor) Counts() (forwarded, notEntrance, bad, foreign, noEntrance, inject, kind uint64) {
	s := &a.stats
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Forwarded, s.NotEntrance, s.BadPacket, s.ForeignSrc, s.NoEntrance, s.Inject, s.Kind
}

func (a *Anchor) count(p *uint64) {
	a.stats.mu.Lock()
	*p++
	a.stats.mu.Unlock()
}

// Handle is the sfcp.IngressVPNHandler of M: a packet the user sent through
// entrance from.
func (a *Anchor) Handle(from sfcp.Identity, kind uint8, app [32]byte, packet []byte) {
	if kind != sfcp.IngressVPNUp {
		a.count(&a.stats.Kind)
		return
	}
	if why := a.rules.Entrance(app, from); why != "" {
		a.count(&a.stats.NotEntrance)
		logsub.Changed(logsub.Network, entranceLogKey(from), "%s", ReasonNotEntrance)
		return
	}
	logsub.ClearChanged(logsub.Network, entranceLogKey(from))
	a.accept(from, app, packet)
}

// entranceLogKey keys the refusal log by sender, so one refused member does
// not hide behind (or keep resetting) the line of a good one. Bounded by the
// members of the cluster.
func entranceLogKey(from sfcp.Identity) string {
	return fmt.Sprintf("vpn-forward/entrance/%x", from[:4])
}

// HandleLocal is the packet of the entrance on this very node: nothing is
// forwarded between nodes, so no permit is asked, but the source address is
// judged the same way.
func (a *Anchor) HandleLocal(self sfcp.Identity, app [32]byte, packet []byte) {
	a.accept(self, app, packet)
}

func (a *Anchor) accept(entrance sfcp.Identity, app [32]byte, packet []byte) {
	src, _, ok := ParseIP(packet)
	if !ok {
		a.count(&a.stats.BadPacket)
		logsub.Changed(logsub.Network, "vpn-forward/packet", "%s", ReasonBadPacket)
		return
	}
	if !a.rules.Owns(app, src) {
		// A compromised entrance cannot speak for an address that is not a
		// user of the app: its WireGuard peer limits the source too, but this
		// node does not rely on that.
		a.count(&a.stats.ForeignSrc)
		logsub.Changed(logsub.Network, "vpn-forward/src", "%s", ReasonForeignSrc)
		return
	}
	if err := a.inj.Inject(app, src, packet); err != nil {
		a.count(&a.stats.Inject)
		logsub.Changed(logsub.Network, "vpn-forward/inject", "%s", injectReasonOf(err))
		return
	}
	a.remember(app, src, entrance)
	a.count(&a.stats.Forwarded)
}

func (a *Anchor) remember(app [32]byte, addr netip.Addr, entrance sfcp.Identity) {
	k := through{app, addr}
	a.mu.Lock()
	if _, ok := a.from[k]; ok || len(a.from) < maxRemembered {
		a.from[k] = entrance
	}
	a.mu.Unlock()
}

// Entrance returns the entrance an address last came through.
func (a *Anchor) Entrance(app [32]byte, addr netip.Addr) (sfcp.Identity, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e, ok := a.from[through{app, addr}]
	return e, ok
}

func (a *Anchor) forgetAddr(app [32]byte, addr netip.Addr, entrance sfcp.Identity) {
	a.mu.Lock()
	if a.from[through{app, addr}] == entrance {
		delete(a.from, through{app, addr})
	}
	a.mu.Unlock()
}

// Forget drops everything remembered about entrance (its session closed).
func (a *Anchor) Forget(entrance sfcp.Identity) {
	a.mu.Lock()
	for k, e := range a.from {
		if e == entrance {
			delete(a.from, k)
		}
	}
	a.mu.Unlock()
}

// Return sends a packet for a user back to the entrance the user's address
// last came through. When the packet does not fit the path it returns the ICMP
// reply the packet's sender should get (the plane puts it back), and sent is
// false.
func (a *Anchor) Return(app [32]byte, packet []byte) (reply []byte, sent bool) {
	_, dst, ok := ParseIP(packet)
	if !ok {
		a.count(&a.stats.BadPacket)
		return nil, false
	}
	e, ok := a.Entrance(app, dst)
	if !ok {
		a.count(&a.stats.NoEntrance)
		logsub.Changed(logsub.Network, "vpn-forward/return", "%s", ReasonNoEntrance)
		return nil, false
	}
	// The way back is judged like the way in: a node that lost its permit
	// gets nothing more, and is forgotten.
	if e != a.self && a.rules.Entrance(app, e) != "" {
		a.forgetAddr(app, dst, e)
		a.count(&a.stats.NotEntrance)
		logsub.Changed(logsub.Network, entranceLogKey(e), "%s", ReasonNotEntrance)
		return nil, false
	}
	return trySend(a.link, e, sfcp.IngressVPNDown, app, packet)
}

// Entrance is the sending side on node G.
type Entrance struct {
	link Link
}

// NewEntrance returns the sending side.
func NewEntrance(link Link) *Entrance { return &Entrance{link: link} }

// Forward sends the packet the user sent to the anchor. When it does not fit
// the path it returns the ICMP reply for the user, and sent is false.
func (e *Entrance) Forward(anchor sfcp.Identity, app [32]byte, packet []byte) (reply []byte, sent bool) {
	return trySend(e.link, anchor, sfcp.IngressVPNUp, app, packet)
}
