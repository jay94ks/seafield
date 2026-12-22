// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"slices"

	"github.com/jay94ks/seafield/internal/access"
)

// Transit modes of a network: whether the user packets of the network may
// travel through a relay when two members have no direct path.
const (
	// TransitAuto: any relay whose permit names the network.
	TransitAuto = "auto"
	// TransitExit: only the listed exits, the first live one in order; when
	// all of them are down the network is closed to relayed traffic, and
	// nothing falls back to another path.
	TransitExit = "exit"
)

// MaxTransitExits bounds the exit list of one network.
const MaxTransitExits = 8

// NetworkTransit is one TUN network's relay setting (nil: off), the same on
// every member. It can only choose among relays an administrator's transit
// permit already names for the network; it never widens one.
type NetworkTransit struct {
	Mode string
	// Exits are node ids in priority order (Mode exit only).
	Exits []string `json:",omitempty"`
}

func (t *NetworkTransit) valid() bool {
	if t == nil {
		return true
	}
	switch t.Mode {
	case TransitAuto:
		return len(t.Exits) == 0
	case TransitExit:
		if len(t.Exits) == 0 || len(t.Exits) > MaxTransitExits {
			return false
		}
		for i, e := range t.Exits {
			if !validID(e) || slices.Contains(t.Exits[:i], e) {
				return false
			}
		}
		return true
	}
	return false
}

func cloneNetworkTransit(t *NetworkTransit) *NetworkTransit {
	if t == nil {
		return nil
	}
	v := *t
	v.Exits = slices.Clone(t.Exits)
	return &v
}

func sameNetworkTransit(a, b *NetworkTransit) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Mode == b.Mode && slices.Equal(a.Exits, b.Exits)
}

// SetTransit sets (nil: turns off) a tenant TUN network's relay setting on
// every member in place (set-network-transit), like SetPacketQueue: no
// address, pool, device or member revision changes; the networks revision is
// the CAS, and the authority is the one that changes the packet queue
// (ManageNetwork on every member's node).
func (n Networks) SetTransit(c access.Catalog, actor string, expected uint64, tenant, name string, set *NetworkTransit) (Networks, error) {
	if !validID(tenant) || !validID(name) || !set.valid() {
		return n, ErrPolicy
	}
	if expected != n.revision {
		return n, access.ErrConflict
	}
	var members []Network
	for _, v := range n.networks {
		if v.Tenant == tenant && v.Logical == name {
			members = append(members, v)
		}
	}
	if len(members) == 0 {
		return n, ErrPolicy
	}
	for _, v := range members {
		if c.Authorize(actor, tenant, access.ManageNetwork, v.Node) != nil {
			return n, access.ErrDenied
		}
		if v.System || v.Draining || v.PendingChange != 0 {
			return n, ErrPolicy
		}
	}
	if sameNetworkTransit(members[0].Transit, set) {
		return n, access.ErrConflict
	}
	q, err := n.clone()
	if err != nil {
		return n, err
	}
	for _, v := range members {
		v.Transit = cloneNetworkTransit(set)
		q.networks[key(v.Tenant, v.ID)] = ownNetwork(v)
	}
	return q, nil
}
