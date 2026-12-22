// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/l4"
	"github.com/jay94ks/seafield/internal/ingress/l4route"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub"
)

// L4 seats (ingress-l4.md): a tcp seat of the installed tree at this node is
// a listener of the l4 engine. The seat is a point (the Routable, with its
// sources and limits) and a balance slot (its entries name the app targets);
// the backends are those the target's instance holds up, so a replaced or
// drained backend follows the HTTP side's own state. The engine knows
// nothing of the tree: SyncL4 makes the running services exactly the seats
// this node should serve, so a seat that is removed, switched off or whose
// port permit was revoked stops listening (the records stay) and a permit
// that comes back resumes it.

// l4State is the manager's L4 side (l4Mu).
type l4State struct {
	engine *l4.Manager
	// noted are the log keys of seats that said why they do not serve; the
	// set is bounded by the tree's seats.
	noted map[string]bool
}

type l4Seat struct {
	id      string // the address text: protocol, node and port
	tenant  string
	node    string
	port    uint16
	slot    tree.Slot
	proto   string // "tcp" or "udp"
	config  l4route.TCPConfig
	udp     l4route.UDPConfig
	invalid string // why the seat cannot serve, "" when it can
}

// l4Seats lists the tcp and udp seats of t that are placed on node, by address. A
// seat needs its point and its slot; one without the other has nothing to
// serve and is not listed.
func l4Seats(t tree.Tree, node string) []l4Seat {
	var out []l4Seat
	for _, p := range t.Points {
		a := p.Address
		if !a.L4() || a.Node != node || p.Routable == nil || len(a.Ports) != 1 || (a.Proto != "tcp" || p.Kind != tree.PointTCP) && (a.Proto != "udp" || p.Kind != tree.PointUDP) {
			continue
		}
		var slot *tree.Slot
		for _, s := range t.Slots {
			if s.Address.L4() && s.Address.String() == a.String() {
				s := s
				slot = &s
				break
			}
		}
		if slot == nil {
			continue
		}
		seat := l4Seat{id: a.String(), tenant: p.Owner.Tenant, node: a.Node, port: a.Ports[0], slot: *slot, proto: a.Proto}
		if len(p.Routable.Config) != 0 {
			// The Routable compiled when it was admitted; a latest-tag kind
			// may carry keys this build does not know, which are ignored.
			var err error
			if a.Proto == "udp" {
				err = json.Unmarshal(p.Routable.Config, &seat.udp)
			} else {
				err = json.Unmarshal(p.Routable.Config, &seat.config)
			}
			if err != nil {
				seat.invalid = "the seat's config does not read"
			}
		}
		out = append(out, seat)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// SyncL4 makes the L4 services this node runs those of the installed tree:
// the tcp seats placed on self whose port grants cover them. With the tree
// gate closed nothing is served. A seat that is not served says why, once
// per change of reason.
func (m *Manager) SyncL4(self string, grants tree.PortGrants) error {
	m.l4Mu.Lock()
	defer m.l4Mu.Unlock()
	if m.l4.engine == nil {
		m.l4.engine = l4.NewManager(l4Dialer{m})
		m.l4.noted = map[string]bool{}
		m.l4.engine.SetCharger(m.l4Charger(m.roles.Load()))
	}
	var specs []l4.TCP
	var udps []l4.UDP
	seen := map[string]bool{}
	if rt := m.tree.Load(); rt != nil && m.treeOpen.Load() && self != "" {
		bind := m.nodeBindHost()
		if !bind.IsValid() {
			bind = netip.IPv6Unspecified()
		}
		for _, seat := range l4Seats(rt.view.Tree(), self) {
			key := "l4-seat/" + seat.id
			why := m.l4Why(rt, seat, grants)
			if why != "" {
				seen[key] = true
				m.l4.noted[key] = true
				logsub.Changed(logsub.Ingress, key, "ingress %s seat %s is not served: %s", seat.proto, seat.id, why)
				continue
			}
			if seat.proto == "udp" {
				spec, err := m.l4UDPSpec(rt, seat, netip.AddrPortFrom(bind, seat.port))
				if err != nil {
					seen[key] = true
					m.l4.noted[key] = true
					logsub.Changed(logsub.Ingress, key, "ingress udp seat %s is not served: %v", seat.id, err)
					continue
				}
				udps = append(udps, spec)
				continue
			}
			spec, err := m.l4Spec(rt, seat, netip.AddrPortFrom(bind, seat.port))
			if err != nil {
				seen[key] = true
				m.l4.noted[key] = true
				logsub.Changed(logsub.Ingress, key, "ingress tcp seat %s is not served: %v", seat.id, err)
				continue
			}
			specs = append(specs, spec)
		}
	}
	m.syncVPN(m.tree.Load(), self, grants, seen)
	var hands []l4.TCP
	if rt := m.tree.Load(); rt != nil && m.treeOpen.Load() {
		for _, seat := range passthroughSeats(rt.view.Tree()) {
			key := "pass-seat/" + seat.id
			if seat.invalid != "" || seat.slot.Off || seat.slot.Disabled != nil {
				why := seat.invalid
				if why == "" {
					why = "the slot is switched off"
				}
				seen[key] = true
				m.l4.noted[key] = true
				logsub.Changed(logsub.Ingress, key, "ingress passthrough seat %s is not served: %s", seat.id, why)
				continue
			}
			spec, err := m.l4Spec(rt, seat, netip.AddrPort{})
			if err != nil {
				seen[key] = true
				m.l4.noted[key] = true
				logsub.Changed(logsub.Ingress, key, "ingress passthrough seat %s is not served: %v", seat.id, err)
				continue
			}
			hands = append(hands, spec)
		}
	}
	for key := range m.l4.noted {
		if !seen[key] {
			logsub.ClearChanged(logsub.Ingress, key)
			delete(m.l4.noted, key)
		}
	}
	active := len(specs)+len(udps)+len(hands) > 0
	if active {
		m.wakeRole()
	}
	m.l4Active.Store(active)
	return errors.Join(m.l4.engine.Apply(specs), m.l4.engine.ApplyUDP(udps), m.l4.engine.ApplyHandoff(hands))
}

// passthroughSeats lists the TLS passthrough seats of t: a port point of the
// passthrough kind and the slot at the same address. The node has no listener
// of them; the gateway on the seat's port hands each connection whose server
// name matches. Which node serves is the placement of the slot, judged per
// connection, and the permit is domain ownership, so no port grant applies.
func passthroughSeats(t tree.Tree) []l4Seat {
	var out []l4Seat
	for _, p := range t.Points {
		if !p.IsPassthrough() || len(p.Address.Ports) != 1 {
			continue
		}
		var slot *tree.Slot
		for _, s := range t.Slots {
			if s.Address.String() == p.Address.String() {
				s := s
				slot = &s
				break
			}
		}
		if slot == nil {
			continue
		}
		seat := l4Seat{id: p.Address.String(), tenant: p.Owner.Tenant, port: p.Address.Ports[0], slot: *slot, proto: "tcp"}
		if len(p.Routable.Config) != 0 {
			if err := json.Unmarshal(p.Routable.Config, &seat.config); err != nil {
				seat.invalid = "the seat's config does not read"
			}
		}
		out = append(out, seat)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// handoffL4 serves c as passthrough seat key; false when this node serves no
// such seat (c is untouched).
func (m *Manager) handoffL4(key string, c net.Conn) bool {
	m.l4Mu.Lock()
	engine := m.l4.engine
	m.l4Mu.Unlock()
	return engine != nil && engine.Handoff(key, c)
}

// l4Why says why a seat does not serve, "" when it does.
func (m *Manager) l4Why(rt *treeRouter, seat l4Seat, grants tree.PortGrants) string {
	switch {
	case seat.invalid != "":
		return seat.invalid
	case seat.slot.Off || seat.slot.Disabled != nil:
		return "the slot is switched off"
	case grants == nil || !grants.Allows(seat.tenant, seat.node, seat.port):
		return "no port grant covers the seat"
	}
	return ""
}

func (m *Manager) l4Spec(rt *treeRouter, seat l4Seat, bind netip.AddrPort) (l4.TCP, error) {
	spec := l4.TCP{Key: seat.id, Bind: bind, Backends: m.l4Backends(rt, seat.slot)}
	for _, s := range seat.config.Sources {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return l4.TCP{}, errors.New("a source of the seat is not a CIDR")
		}
		spec.Sources = append(spec.Sources, p.Masked())
	}
	node := m.nodeLimits()
	spec.Connections, spec.PerClient = node.L4Connections, node.L4PerClient
	if l := seat.config.Limits; l != nil {
		spec.Connections = l4Limit(l.Connections, node.L4Connections)
		spec.PerClient = l4Limit(l.PerClient, node.L4PerClient)
	}
	return spec, nil
}

// l4UDPSpec is l4Spec for a udp seat: its sources and flow limits.
func (m *Manager) l4UDPSpec(rt *treeRouter, seat l4Seat, bind netip.AddrPort) (l4.UDP, error) {
	spec := l4.UDP{Key: seat.id, Bind: bind, Backends: m.l4Backends(rt, seat.slot)}
	for _, s := range seat.udp.Sources {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return l4.UDP{}, errors.New("a source of the seat is not a CIDR")
		}
		spec.Sources = append(spec.Sources, p.Masked())
	}
	node := m.nodeLimits()
	spec.Flows, spec.PPS = node.UDPFlows, node.UDPPPS
	if l := seat.udp.Limits; l != nil {
		spec.Flows = l4Limit(l.Flows, node.UDPFlows)
		spec.PPS = l4Limit(l.PPS, node.UDPPPS)
	}
	return spec, nil
}

// l4Backends reads the live backends of the slot's entries at the time of
// each connection: the target's instance holds them, so a backend that goes
// down or is replaced is followed at once and the engine keeps no copy.
func (m *Manager) l4Backends(rt *treeRouter, slot tree.Slot) func() []l4.Backend {
	return func() []l4.Backend {
		index := m.treeApps.Load()
		if index == nil || rt.appOf == nil {
			return nil
		}
		now := uint64(time.Now().UnixMilli())
		var out []l4.Backend
		for _, e := range slot.Entries {
			if e.Off || m.slotHeld(slot.ID, e.ID, now) {
				continue
			}
			tenant, app, ok := rt.appOf(e.Target)
			if !ok {
				continue
			}
			b, ok := (*index)[tenant+"\x00"+app]
			if !ok || b.instance.controlDraining.Load() {
				continue
			}
			service, ok := targetService(b.spec, e.Target)
			if !ok {
				continue
			}
			for _, bs := range b.instance.upBackends(service) {
				out = append(out, l4.Backend{ID: bs.ID + "/" + strconv.FormatUint(bs.Generation, 10), Address: bs.where(), Ref: l4Ref{b.instance, b.spec, bs}})
			}
		}
		return out
	}
}

// upBackends are the declared backends of service that are healthy now,
// neither draining nor suspended (serviceUp's own test).
func (i *instance) upBackends(service string) []BackendSpec {
	i.mu.Lock()
	defer i.mu.Unlock()
	j, ok := i.record.Balances[service]
	if !ok {
		return nil
	}
	var out []BackendSpec
	for _, b := range j.Backends {
		declared, exists := backendByID(i.record.Spec, b.Spec.ID, b.Spec.Generation)
		if exists && !declared.Suspended && b.Spec.Healthy && !b.Spec.Draining {
			out = append(out, declared)
		}
	}
	return out
}

type l4Ref struct {
	instance *instance
	spec     Spec
	backend  BackendSpec
}

// l4Dialer reaches a backend as the HTTP side does: a grant stream for a
// granted backend, else its address on the app network this node holds.
type l4Dialer struct{ m *Manager }

func (d l4Dialer) Dial(ctx context.Context, b l4.Backend) (net.Conn, error) {
	ref, ok := b.Ref.(l4Ref)
	if !ok {
		return nil, errors.New("the backend has no handle")
	}
	if ref.backend.Grant != nil {
		g, can := ref.instance.manager.deps.(GrantDialer)
		if !can {
			return nil, &GrantError{Code: "unreachable", Err: errNoGrantDialer}
		}
		return g.DialGrant(ctx, ref.backend)
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "tcp", netip.AddrPortFrom(ref.backend.Address, ref.backend.Port).String())
}

// DialPacket reaches a backend's datagram side: its address on the app
// network this node holds, or for a granted backend (a gateway that is not a
// member of the network) a framed datagram stream through its owner, under
// the same limited permission as a tcp grant.
func (d l4Dialer) DialPacket(ctx context.Context, b l4.Backend) (net.Conn, error) {
	ref, ok := b.Ref.(l4Ref)
	if !ok {
		return nil, errors.New("the backend has no handle")
	}
	if ref.backend.Grant != nil {
		g, can := ref.instance.manager.deps.(GrantPacketDialer)
		if !can {
			return nil, &GrantError{Code: "unreachable", Err: errNoGrantDialer}
		}
		return g.DialGrantPacket(ctx, ref.backend)
	}
	var nd net.Dialer
	return nd.DialContext(ctx, "udp", netip.AddrPortFrom(ref.backend.Address, ref.backend.Port).String())
}

// closeL4 stops every L4 service (Close).
func (m *Manager) closeL4() {
	m.l4Mu.Lock()
	defer m.l4Mu.Unlock()
	if m.l4.engine != nil {
		m.l4.engine.Close()
	}
}
