// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"net/netip"
	"slices"
	"sort"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/l4route"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// Why an entrance is left out of a client's settings. Fixed texts: they name
// no key, address or tenant of anyone.
const (
	VPNReasonUnreachable = "the node could not be asked for its server key"
	VPNReasonOffline     = "the node's sfvd is not running or not connected to its sfcd"
	VPNReasonNotReported = "the node's sfvd has not reported its key to its sfcd yet (sfcd just restarted)"
	VPNReasonNoKey       = "the node's sfvd holds no server key"
	VPNReasonProtocol    = "the node's sfvd does not support WireGuard"
	VPNReasonNoSeat      = "the virtual app has no VPN seat on this node"
	VPNReasonNoAddress   = "the node announces no external address (its external gateway is off or has none)"
)

// VPNEntranceView is what a client needs to reach one entrance of a virtual
// app: the node's server public key, the UDP port of its seat and the external
// addresses the node announces. The key is in no book (only sfvd holds it): the
// server that answers asks each node live and fills KeyID, PublicKey and SFVD.
// Reasons says why it cannot be used yet; an entrance with reasons has no
// complete Endpoint.
type VPNEntranceView struct {
	Node string
	// KeyID and PublicKey (base64) are what the node's sfvd reported when it
	// was asked; empty when it could not be asked or holds none. SFVD is its
	// version.
	KeyID     string   `json:",omitempty"`
	SFVD      string   `json:",omitempty"`
	PublicKey string   `json:",omitempty"`
	Port      uint16   `json:",omitempty"`
	Addresses []string `json:",omitempty"`
	Reasons   []string `json:",omitempty"`
}

// VPNConfigView is what the settings of one virtual app are made of, all read
// from committed books. Routes are what a client sends through the VPN: the
// app's client pool and the ranges of its network.
type VPNConfigView struct {
	Routes    []string
	Entrances []VPNEntranceView
}

// Complete says the entrance has everything a client needs.
func (v VPNEntranceView) Complete() bool {
	return len(v.Reasons) == 0 && v.PublicKey != "" && v.Port != 0 && len(v.Addresses) > 0
}

// VPNConfigOf reads the entrances of a virtual app from the committed books. The announced external
// address is announce-only (never checked against the node's interfaces): a
// node behind NAT binds a private address and announces its public one, and
// the seat's bind address is not what a client can reach.
func (p Policy) VPNConfigOf(s state.State, app VirtualApp) (VPNConfigView, error) {
	tr, err := p.IngressTree(s)
	if err != nil {
		return VPNConfigView{}, err
	}
	im, err := p.IngressManagement(s)
	if err != nil {
		return VPNConfigView{}, err
	}
	res, err := p.Resources(s)
	if err != nil {
		return VPNConfigView{}, err
	}
	return vpnConfigFrom(app, tr.Tree, im, res.Networks.AllNetworks()), nil
}

// vpnConfigFrom is VPNConfigOf over books already read.
func vpnConfigFrom(app VirtualApp, t tree.Tree, im IngressManagement, networks []tenancy.Network) VPNConfigView {
	out := VPNConfigView{Entrances: []VPNEntranceView{}}
	routes := map[string]bool{}
	if pre, err := netip.ParsePrefix(app.Pool); err == nil {
		routes[pre.Masked().String()] = true
	}
	for _, n := range networks {
		if n.Tenant != app.Tenant || n.Logical != app.Network {
			continue
		}
		for _, sn := range n.Pools {
			if sn.Prefix.IsValid() {
				routes[sn.Prefix.Masked().String()] = true
			}
		}
	}
	for r := range routes {
		out.Routes = append(out.Routes, r)
	}
	sort.Strings(out.Routes)
	for _, node := range app.Gateways {
		v := VPNEntranceView{Node: node}
		if port, ok := vpnSeatPort(t, app, node); ok {
			v.Port = port
		} else {
			v.Reasons = append(v.Reasons, VPNReasonNoSeat)
		}
		if rec, ok := im.NodeGateways(node); ok && rec.Configuration.External.Enabled {
			for _, a := range rec.Configuration.External.Addresses {
				v.Addresses = append(v.Addresses, a.String())
			}
			sort.Strings(v.Addresses)
		}
		if len(v.Addresses) == 0 {
			v.Reasons = append(v.Reasons, VPNReasonNoAddress)
		}
		out.Entrances = append(out.Entrances, v)
	}
	return out
}

// vpnSeatPort is the UDP port of the VPN seat of app on node.
func vpnSeatPort(t tree.Tree, app VirtualApp, node string) (uint16, bool) {
	ids := make([]string, 0, len(t.Points))
	for id := range t.Points {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		pt := t.Points[id]
		a := pt.Address
		if !a.L4() || a.Node != node || a.Proto != tree.ProtoUDP || pt.Kind != tree.PointUDP || pt.Routable == nil || len(a.Ports) != 1 || pt.Owner.Tenant != app.Tenant {
			continue
		}
		if k, ok := tree.ParseKind(pt.Routable.Resolved); !ok || k != l4route.VPN {
			continue
		}
		var c l4route.VPNConfig
		if json.Unmarshal(pt.Routable.Config, &c) != nil || c.App != app.App {
			continue
		}
		return a.Ports[0], true
	}
	return 0, false
}
