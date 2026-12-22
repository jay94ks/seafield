// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"sort"

	"github.com/jay94ks/seafield/internal/ingress/l4route"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub"
)

// VPNSeat is a udp seat of this node that is an entrance of a virtual app
// (ingress/vpn:v1). The gateway does not bind its port: the VPN daemon owns
// it, and it asks the node which seats to serve (the daemon queries sfcd and
// sfcd never pushes: next-version/network-vpn.md). Tenant and App name the
// virtual app of the control/virtual-apps book.
type VPNSeat struct {
	ID      string // the seat's address text
	Tenant  string
	App     string
	Port    uint16
	Sources []netip.Prefix // client ranges allowed; none means any
}

// vpnSeats is the node's answer to "which VPN seats do I serve". Version
// moves on each change of the list, and changed is closed (and replaced) at
// that moment: a waiting query wakes without polling.
type vpnSeats struct {
	list    []VPNSeat
	version uint64
	changed chan struct{}
}

// VPNSeats is the list of VPN seats this node serves now and its version.
// The list is a copy.
func (m *Manager) VPNSeats() ([]VPNSeat, uint64) {
	m.l4Mu.Lock()
	defer m.l4Mu.Unlock()
	return slices.Clone(m.vpn.list), m.vpn.version
}

// WaitVPNSeats returns the list at once when its version is not after, and
// otherwise when the list changes or ctx ends (then ctx's error, with the
// current list). It is the pull side of the VPN daemon's seat query.
func (m *Manager) WaitVPNSeats(ctx context.Context, after uint64) ([]VPNSeat, uint64, error) {
	for {
		m.l4Mu.Lock()
		if m.vpn.version != after || m.vpn.changed == nil {
			list, v := slices.Clone(m.vpn.list), m.vpn.version
			m.l4Mu.Unlock()
			return list, v, nil
		}
		ch := m.vpn.changed
		m.l4Mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			list, v := m.VPNSeats()
			return list, v, ctx.Err()
		}
	}
}

// vpnEntrancesBox holds the virtual apps book the node serves seats by.
type vpnEntrancesBox struct{ e tree.VPNEntrances }

func (b *vpnEntrancesBox) get() tree.VPNEntrances {
	if b == nil {
		return nil
	}
	return b.e
}

// SetVPNEntrances sets the virtual apps book (read from the committed state)
// the node checks its VPN seats against each time it serves them. Until it
// is set, no VPN seat is served: a seat is never served on a guess.
func (m *Manager) SetVPNEntrances(e tree.VPNEntrances) {
	m.vpnEntrances.Store(&vpnEntrancesBox{e})
}

// vpnSeatsOf lists the VPN seats of t placed on node, with the reason for
// each seat that cannot be served (reasons[id]). A VPN seat needs no slot.
func vpnSeatsOf(t tree.Tree, node string, grants tree.PortGrants, entrances tree.VPNEntrances) (list []VPNSeat, reasons map[string]string) {
	reasons = map[string]string{}
	for _, p := range t.Points {
		a := p.Address
		if !a.L4() || a.Node != node || a.Proto != tree.ProtoUDP || p.Kind != tree.PointUDP || p.Routable == nil || len(a.Ports) != 1 {
			continue
		}
		if k, ok := tree.ParseKind(p.Routable.Resolved); !ok || k != l4route.VPN {
			continue
		}
		seat := VPNSeat{ID: a.String(), Tenant: p.Owner.Tenant, App: tree.VPNApp(p.Routable.Config), Port: a.Ports[0]}
		var c l4route.VPNConfig
		switch {
		case json.Unmarshal(p.Routable.Config, &c) != nil || c.App == "":
			reasons[seat.ID] = "the seat's config does not read"
			continue
		case grants == nil || !grants.Allows(seat.Tenant, seat.Node(), seat.Port):
			reasons[seat.ID] = "no port grant covers the seat"
			continue
		case entrances == nil:
			reasons[seat.ID] = "the virtual apps book is not read yet"
			continue
		}
		// Admission checked the entrance list once, when the seat was set; a
		// later change of the list must take the seat down here.
		switch entrances.Entrance(seat.Tenant, c.App, node) {
		case tree.VPNNoApp:
			reasons[seat.ID] = "the tenant no longer has the virtual app"
			continue
		case tree.VPNNotEntrance:
			reasons[seat.ID] = "the node is no longer an entrance of the virtual app"
			continue
		}
		bad := false
		for _, s := range c.Sources {
			pre, err := netip.ParsePrefix(s)
			if err != nil {
				bad = true
				break
			}
			seat.Sources = append(seat.Sources, pre.Masked())
		}
		if bad {
			reasons[seat.ID] = "a source of the seat is not a CIDR"
			continue
		}
		list = append(list, seat)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list, reasons
}

// Node is the node of the seat: its id is the address text's node part.
func (s VPNSeat) Node() string {
	a, err := tree.ParseAddress(s.ID)
	if err != nil {
		return ""
	}
	return a.Node
}

// syncVPN makes the VPN seat list that of the installed tree (l4Mu held).
// A seat that is not served says why, once per change of reason; the list's
// version moves only when the list really changes.
func (m *Manager) syncVPN(rt *treeRouter, self string, grants tree.PortGrants, seen map[string]bool) {
	var list []VPNSeat
	if rt != nil && m.treeOpen.Load() && self != "" {
		var reasons map[string]string
		list, reasons = vpnSeatsOf(rt.view.Tree(), self, grants, m.vpnEntrances.Load().get())
		for id, why := range reasons {
			key := "vpn-seat/" + id
			seen[key] = true
			m.l4.noted[key] = true
			logsub.Changed(logsub.Ingress, key, "ingress vpn seat %s is not served: %s", id, why)
		}
	}
	if slices.EqualFunc(list, m.vpn.list, func(a, b VPNSeat) bool {
		return a.ID == b.ID && a.Tenant == b.Tenant && a.App == b.App && a.Port == b.Port && slices.Equal(a.Sources, b.Sources)
	}) && m.vpn.changed != nil {
		return
	}
	m.vpn.list = list
	m.vpn.version++
	if m.vpn.changed != nil {
		close(m.vpn.changed)
	}
	m.vpn.changed = make(chan struct{})
}

// EntranceServes reports whether node serves a VPN seat of the virtual app
// tenant/app in tree t: the seat is placed on it, a port grant covers it, and
// the virtual app still lists the node as an entrance. It is the question the
// anchor asks of a node that forwards a user's packets to it, and it is the
// same judgment the node's own daemon is served its seats by, so what the
// entrance may do never differs between the two ends. Losing the placement,
// the grant or the entrance entry makes it false.
func EntranceServes(t tree.Tree, node string, grants tree.PortGrants, entrances tree.VPNEntrances, tenant, app string) bool {
	list, _ := vpnSeatsOf(t, node, grants, entrances)
	for _, s := range list {
		if s.Tenant == tenant && s.App == app {
			return true
		}
	}
	return false
}
