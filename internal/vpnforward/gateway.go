// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"net/netip"
	"sync"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Reasons logged by the dispatcher. No packet bytes or keys.
const (
	ReasonNoAnchorSlot = "this node is no anchor of any virtual app now: an Up datagram is dropped"
	ReasonNoEntranceSl = "this node has no entrance side: a Down datagram is dropped"
	ReasonNotCandidate = "a Down datagram came from a node that is no committed anchor candidate of the app"
	ReasonNotReserved  = "a Down datagram is for an address that is no reserved address of the app"
)

// DownRules is what the entrance side judges a Down datagram by, from
// committed state: who may send it and what it may be for.
type DownRules interface {
	// Candidate says whether node is a committed anchor candidate of app.
	Candidate(app [32]byte, node sfcp.Identity) bool
	// Owns says whether addr is a reserved address of a user of app.
	Owns(app [32]byte, addr netip.Addr) bool
}

// Sink takes a packet that came back for a user of app: the entrance writes it
// into the stream of the seat that user entered through.
type Sink interface {
	Deliver(app [32]byte, packet []byte)
}

// Dispatcher is the one OnIngressVPN handler of a node. Up goes to the anchor
// side (a settable slot: a node is an anchor only while the plan says so),
// Down to the entrance side after it is judged.
type Dispatcher struct {
	rules DownRules

	mu     sync.RWMutex
	anchor *Anchor
	sink   Sink
	keys   AppKeys
}

// NewDispatcher returns a dispatcher with no anchor and no entrance side.
func NewDispatcher(rules DownRules) *Dispatcher { return &Dispatcher{rules: rules} }

// SetAnchor sets or (nil) clears the anchor side. A swap loses no state of the
// caller: the anchor object keeps its own live memory.
func (d *Dispatcher) SetAnchor(a *Anchor) { d.mu.Lock(); d.anchor = a; d.mu.Unlock() }

// SetSink sets or clears the entrance side.
func (d *Dispatcher) SetSink(s Sink) { d.mu.Lock(); d.sink = s; d.mu.Unlock() }

func (d *Dispatcher) sides() (*Anchor, Sink) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.anchor, d.sink
}

// Handle is the sfcp.IngressVPNHandler of the node.
func (d *Dispatcher) Handle(from sfcp.Identity, kind uint8, app [32]byte, packet []byte) {
	a, s := d.sides()
	switch kind {
	case sfcp.IngressVPNUp:
		if a == nil {
			logsub.Changed(logsub.Network, d.keys.Key("vpn-forward/no-anchor", app), "%s", ReasonNoAnchorSlot)
			return
		}
		logsub.ClearChanged(logsub.Network, d.keys.Key("vpn-forward/no-anchor", app))
		a.Handle(from, kind, app, packet)
	case sfcp.IngressVPNDown:
		d.down(from, app, packet, s)
	}
}

func (d *Dispatcher) down(from sfcp.Identity, app [32]byte, packet []byte, s Sink) {
	if !d.rules.Candidate(app, from) {
		logsub.Changed(logsub.Network, entranceLogKey(from)+"/down", "%s", ReasonNotCandidate)
		return
	}
	logsub.ClearChanged(logsub.Network, entranceLogKey(from)+"/down")
	_, dst, ok := ParseIP(packet)
	if !ok || !d.rules.Owns(app, dst) {
		logsub.Changed(logsub.Network, d.keys.Key("vpn-forward/down-dst", app), "%s", ReasonNotReserved)
		return
	}
	if s == nil {
		logsub.Changed(logsub.Network, d.keys.Key("vpn-forward/no-entrance", app), "%s", ReasonNoEntranceSl)
		return
	}
	s.Deliver(app, packet)
}

// LocalLink is the Link of a node that can be both ends: a datagram for this
// node itself goes straight to its own side (the transport has no session to
// itself), anything else to the transport.
type LocalLink struct {
	Self sfcp.Identity
	Out  Link
	D    *Dispatcher
}

// SendIngressVPN implements Link.
func (l LocalLink) SendIngressVPN(to sfcp.Identity, kind uint8, app [32]byte, packet []byte) error {
	if to != l.Self {
		return l.Out.SendIngressVPN(to, kind, app, packet)
	}
	a, s := l.D.sides()
	switch kind {
	case sfcp.IngressVPNUp:
		if a == nil {
			logsub.Changed(logsub.Network, l.D.keys.Key("vpn-forward/no-anchor", app), "%s", ReasonNoAnchorSlot)
			return nil
		}
		a.HandleLocal(l.Self, app, packet) // nothing crosses nodes: no permit, the source is still judged
	case sfcp.IngressVPNDown:
		l.D.down(l.Self, app, packet, s)
	}
	return nil
}
