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
	"encoding/binary"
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
	ReasonPolicy      = "the network plane's policy refused the packet: dropped"
	// ReasonPlanePrefix starts the line that gives the plane's own reason.
	ReasonPlanePrefix = "the network plane refused a user's packet, dropped: "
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

// holder is the entrance a user address is held through, and the stamp of the
// handshake that put it there (the entrance's own clock, as announced; a user
// seen only by a packet has the stamp of what it replaced, plus one).
type holder struct {
	entrance sfcp.Identity
	at       uint64
}

// Live is one user an entrance holds live: its address and the time its
// handshake was seen (unix nanoseconds on the entrance's clock).
type Live struct {
	Addr netip.Addr
	At   uint64
}

// Anchor is the receiving side on node M.
type Anchor struct {
	self  sfcp.Identity // this node: an entrance that is this node needs no permit
	rules Rules
	inj   Injector
	link  Link

	mu   sync.Mutex
	from map[through]holder // the entrance an address is held through

	stats Stats
}

// Stats counts drops by reason. No packet bytes or identities.
type Stats struct {
	mu                                                                      sync.Mutex
	Forwarded, NotEntrance, BadPacket, ForeignSrc, NoEntrance, Inject, Kind uint64
}

// NewAnchor returns the receiving side.
func NewAnchor(self sfcp.Identity, r Rules, inj Injector, link Link) *Anchor {
	return &Anchor{self: self, rules: r, inj: inj, link: link, from: map[through]holder{}}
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

// ReasonNotOwned is logged for a packet for an address that is no user address
// of the app (any more): it is dropped, not sent to an entrance.
const ReasonNotOwned = "a packet came back for an address that is no user address of the app: dropped"

// ReasonBadLive is logged for a Live datagram that is not a list of IPv4
// addresses.
const ReasonBadLive = "the live address list of an entrance is malformed"

// ErrLiveLagging is HandleLive's answer when it skipped an address because the
// committed books it reads do not (yet) show it as a user address of the app: the
// entrance asks again, so a node that is behind on the books does not make the
// entrance believe it was told. What could be taken was taken.
var ErrLiveLagging = errors.New("an address of the live list is no user address of the app in the books this node reads")

// HandleLive takes the list of users entrance from holds live (the VPNLive
// request). It is judged like a packet: the sender must be an entrance of the
// app with a port permit, and every address a user of the app (a foreign one is
// skipped). The entrance's earlier list is replaced (a dropped address is
// forgotten only while that entrance holds it), and a user another entrance
// holds with a newer handshake stays there, whatever arrived last, so a user
// that only listens is reachable after the anchor changed without having to
// send first. A refusal is an error and changes nothing.
func (a *Anchor) HandleLive(from sfcp.Identity, app [32]byte, list []byte) error {
	if why := a.rules.Entrance(app, from); why != "" {
		a.count(&a.stats.NotEntrance)
		logsub.Changed(logsub.Network, entranceLogKey(from), "%s", ReasonNotEntrance)
		return errors.New(ReasonNotEntrance)
	}
	logsub.ClearChanged(logsub.Network, entranceLogKey(from))
	return a.live(from, app, list)
}

// HandleLiveLocal is HandleLive for the entrance on this very node: no permit
// is asked.
func (a *Anchor) HandleLiveLocal(self sfcp.Identity, app [32]byte, list []byte) error {
	return a.live(self, app, list)
}

func (a *Anchor) live(entrance sfcp.Identity, app [32]byte, list []byte) error {
	if len(list)%sfcp.LiveEntrySize != 0 || len(list) > sfcp.LiveEntrySize*sfcp.MaxIngressVPNLive {
		a.count(&a.stats.BadPacket)
		logsub.Changed(logsub.Network, "vpn-forward/live", "%s", ReasonBadLive)
		return errors.New(ReasonBadLive)
	}
	logsub.ClearChanged(logsub.Network, "vpn-forward/live")
	lagging := false
	listed := make(map[netip.Addr]uint64, len(list)/sfcp.LiveEntrySize)
	for i := 0; i+sfcp.LiveEntrySize <= len(list); i += sfcp.LiveEntrySize {
		addr := netip.AddrFrom4([4]byte(list[i : i+4]))
		if !a.rules.Owns(app, addr) {
			a.count(&a.stats.ForeignSrc)
			logsub.Changed(logsub.Network, "vpn-forward/src", "%s", ReasonForeignSrc)
			lagging = true
			continue
		}
		listed[addr] = binary.BigEndian.Uint64(list[i+4 : i+12])
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, h := range a.from {
		if _, in := listed[k.addr]; k.app == app && h.entrance == entrance && !in {
			delete(a.from, k)
		}
	}
	for addr, at := range listed {
		k := through{app, addr}
		old, had := a.from[k]
		switch {
		case had && old.entrance != entrance && old.at >= at:
			// another entrance holds a newer handshake of this address: the
			// user is there now, and arrival order does not decide it
		case had && old.entrance == entrance:
			// the same entrance never lowers its own stamp: a packet's
			// old+1 outranks the list it was listed under
			a.from[k] = holder{entrance, max(old.at, at)}
		case had || len(a.from) < maxRemembered:
			a.from[k] = holder{entrance, at}
		}
	}
	if lagging {
		return ErrLiveLagging
	}
	return nil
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
	old, ok := a.from[k]
	switch {
	case ok && old.entrance == entrance:
	case ok:
		// a packet through another entrance outranks the handshake it replaces
		a.from[k] = holder{entrance, old.at + 1}
	case len(a.from) < maxRemembered:
		a.from[k] = holder{entrance, 0}
	}
	a.mu.Unlock()
}

// Entrance returns the entrance an address last came through.
func (a *Anchor) Entrance(app [32]byte, addr netip.Addr) (sfcp.Identity, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	h, ok := a.from[through{app, addr}]
	return h.entrance, ok
}

// Reaches says whether a packet for the user that has addr can be handed to
// its entrance now: an entrance is known, still permitted, and the address is
// still a user's of the app.
func (a *Anchor) Reaches(app [32]byte, addr netip.Addr) bool {
	e, ok := a.Entrance(app, addr)
	return ok && a.rules.Owns(app, addr) && (e == a.self || a.rules.Entrance(app, e) == "")
}

func (a *Anchor) forgetAddr(app [32]byte, addr netip.Addr, entrance sfcp.Identity) {
	a.mu.Lock()
	if a.from[through{app, addr}].entrance == entrance {
		delete(a.from, through{app, addr})
	}
	a.mu.Unlock()
}

// Forget drops everything remembered about entrance (its session closed).
func (a *Anchor) Forget(entrance sfcp.Identity) {
	a.mu.Lock()
	for k, h := range a.from {
		if h.entrance == entrance {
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
	if !a.rules.Owns(app, dst) {
		a.count(&a.stats.ForeignSrc)
		logsub.Changed(logsub.Network, "vpn-forward/return-owns", "%s", ReasonNotOwned)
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

// EncodeLive is the list an entrance sends an anchor candidate: 12 bytes per
// user, the IPv4 address and the handshake time (unix nanoseconds, big
// endian). Addresses that are not IPv4 are left out; a list longer than
// sfcp.MaxIngressVPNLive is cut, and cut reports it.
func EncodeLive(users []Live) (b []byte, cut bool) {
	b = make([]byte, 0, sfcp.LiveEntrySize*min(len(users), sfcp.MaxIngressVPNLive))
	for _, u := range users {
		addr := u.Addr.Unmap()
		if !addr.Is4() {
			continue
		}
		if len(b) >= sfcp.LiveEntrySize*sfcp.MaxIngressVPNLive {
			return b, true
		}
		v := addr.As4()
		b = append(b, v[:]...)
		b = binary.BigEndian.AppendUint64(b, u.At)
	}
	return b, false
}

// Forward sends the packet the user sent to the anchor. When it does not fit
// the path it returns the ICMP reply for the user, and sent is false.
func (e *Entrance) Forward(anchor sfcp.Identity, app [32]byte, packet []byte) (reply []byte, sent bool) {
	return trySend(e.link, anchor, sfcp.IngressVPNUp, app, packet)
}
