// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"crypto/sha256"
	"net/netip"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// AppID is the 32-byte name of a virtual app on the wire. It is a hash both
// ends derive from the committed tenant and app names, domain separated from
// every other hash of the cluster; the datagram does not say what it means, so
// a node that does not know the app drops it.
func AppID(tenant, app string) [32]byte {
	h := sha256.New()
	h.Write([]byte("sfc/ingress-vpn/app\x00"))
	h.Write([]byte(tenant))
	h.Write([]byte{0})
	h.Write([]byte(app))
	var out [32]byte
	h.Sum(out[:0])
	return out
}

// Committed is the committed state the anchor judges by. It is read again
// whenever the books change; nothing in it is written by this package.
type Committed struct {
	Tree      tree.Tree
	Ports     tree.PortGrants
	Apps      control.VirtualApps
	Addresses control.VPNAddresses
	// NodeOf is the node id of a member key; false for a key that is not a
	// current member.
	NodeOf func(sfcp.Identity) (string, bool)
}

// StateRules is Rules read from one Committed snapshot. Replace the whole
// value when the books change; it holds no locks and is never edited.
type StateRules struct {
	c     Committed
	byID  map[[32]byte]control.VirtualApp
	owned map[[32]byte]map[netip.Addr]bool
	// serves holds, per app, the entrance nodes that serve a seat of it; it is
	// computed once for the snapshot, so a packet costs two lookups and no
	// walk of the ingress tree.
	serves map[[32]byte]map[string]bool
}

// NewStateRules indexes a snapshot.
func NewStateRules(c Committed) *StateRules {
	r := &StateRules{c: c, byID: map[[32]byte]control.VirtualApp{}, owned: map[[32]byte]map[netip.Addr]bool{}, serves: map[[32]byte]map[string]bool{}}
	book := control.VPNEntrancesOf(c.Apps)
	for _, a := range c.Apps.Apps {
		id := AppID(a.Tenant, a.App)
		r.byID[id] = a
		for _, node := range a.Gateways {
			if ingress.EntranceServes(c.Tree, node, c.Ports, book, a.Tenant, a.App) {
				if r.serves[id] == nil {
					r.serves[id] = map[string]bool{}
				}
				r.serves[id][node] = true
			}
		}
	}
	for _, x := range c.Addresses.Addresses {
		id := AppID(x.Tenant, x.App)
		if _, known := r.byID[id]; !known {
			continue
		}
		addr, err := netip.ParseAddr(x.Address)
		if err != nil {
			if p, perr := netip.ParsePrefix(x.Address); perr == nil {
				addr, err = p.Addr(), nil
			}
		}
		if err != nil {
			continue
		}
		if r.owned[id] == nil {
			r.owned[id] = map[netip.Addr]bool{}
		}
		r.owned[id][addr.Unmap()] = true
	}
	return r
}

// Entrance implements Rules: the node must serve a VPN seat of the virtual
// app, which needs its placement, a port grant that covers the seat and its
// entry in the app's entrance list, all at once.
func (r *StateRules) Entrance(app [32]byte, key sfcp.Identity) string {
	if _, ok := r.byID[app]; !ok {
		return "no such virtual app"
	}
	node, ok := r.c.NodeOf(key)
	if !ok {
		return "the sender is not a current member"
	}
	if !r.serves[app][node] {
		return ReasonNotEntrance
	}
	return ""
}

// Owns implements Rules: addr is a reservation of a key of the virtual app.
func (r *StateRules) Owns(app [32]byte, addr netip.Addr) bool {
	return r.owned[app][addr.Unmap()]
}

// Candidate implements DownRules: node is a current member that the app's
// committed declaration lists as an anchor candidate. The same snapshot gives
// Entrance and Owns, so one value serves both sides.
func (r *StateRules) Candidate(app [32]byte, node sfcp.Identity) bool {
	a, ok := r.byID[app]
	if !ok {
		return false
	}
	id, ok := r.c.NodeOf(node)
	return ok && slices.Contains(a.Anchors, id)
}

var (
	_ Rules     = (*StateRules)(nil)
	_ DownRules = (*StateRules)(nil)
)
