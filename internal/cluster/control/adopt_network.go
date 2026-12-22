// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// AdoptNetworkAction registers a TUN network from an export of an older
// cluster (next-version/adopt-command.md). Its payload is exportbundle.Adoption.
const AdoptNetworkAction = "adopt-network"

// NetworkAdoption is the Data of a "networks" item: the network as the new
// cluster's create-tun-network takes it. The owner key and the tunnel
// addresses of a member are the new cluster's own.
type NetworkAdoption struct {
	Tenant, Name string
	Members      []NetworkAdoptionMember
	GatewayMode  string                  `json:",omitempty"`
	Toggles      []tenancy.NetworkToggle `json:",omitempty"`
	PacketQueue  *tenancy.PacketQueue    `json:",omitempty"`
}

// NetworkAdoptionMember is one node's part of an adopted network.
type NetworkAdoptionMember struct {
	Node  string
	Pools []tenancy.Subnet
}

// adoptNetwork is the adopt-network reduction on the resources book. It never
// creates a network over one of the same name (ADOPT_EXISTS); the same export
// digest again is ADOPT_ALREADY. The tenant has to be adopted and every member
// node joined first, and the new cluster's rules for pools and node quotas
// apply as for create-tun-network (a refusal names the item and the rule).
func (p Policy) adoptNetwork(s state.State, c access.Catalog, r Resources, op UserOperation) (tenancy.Networks, map[string][]byte, map[string][]byte, state.Code) {
	refuse := func(code, reason string) (tenancy.Networks, map[string][]byte, map[string][]byte, state.Code) {
		w, rc := state.RefuseCode(code, reason)
		return r.Networks, nil, w, rc
	}
	a, refused, code := adoptionOf(op.Change, "networks")
	if code != state.Applied {
		return r.Networks, nil, refused, code
	}
	var d NetworkAdoption
	if !strictAdoptData(a.Data, &d) || a.OldID != d.Tenant+"/"+d.Name {
		return refuse(AdoptDigestMismatch, "adopt networks: the item's data is not the network "+a.OldID)
	}
	switch r.Networks.AdoptStatus(d.Tenant, d.Name, a.Digest) {
	case "same":
		return refuse(AdoptAlready, "adopt networks: "+a.OldID+" is already adopted from this export")
	case "other":
		return refuse(AdoptExists, "adopt networks: a network "+d.Name+" already exists in tenant "+d.Tenant)
	}
	if t, ok := c.Tenant(d.Tenant); !ok || t.Phase == access.TenantDeleted {
		return refuse(AdoptCheckRefused, "adopt networks: the tenant "+d.Tenant+" of "+a.OldID+" is not adopted yet")
	}
	definition := tenancy.TUNDefinition{Tenant: d.Tenant, Name: d.Name, GatewayMode: d.GatewayMode, Toggles: d.Toggles, PacketQueue: d.PacketQueue}
	if definition.GatewayMode == "" {
		definition.GatewayMode = network.ManagedGatewayMode
	}
	for _, m := range d.Members {
		owner, err := p.workNodeOwner(s, m.Node)
		if err != nil {
			return refuse(AdoptCheckRefused, "adopt networks: the node "+m.Node+" of "+a.OldID+" has not joined this cluster")
		}
		definition.Members = append(definition.Members, tenancy.TUNNode{Node: m.Node, Owner: owner, Pools: slices.Clone(m.Pools)})
	}
	next, err := r.Networks.AdoptTUN(c, r.Quotas, op.Session.User, definition, tenancy.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision})
	switch {
	case errors.Is(err, access.ErrDenied):
		return r.Networks, nil, nil, state.Forbidden
	case errors.Is(err, access.ErrConflict):
		return refuse(AdoptExists, "adopt networks: a network "+d.Name+" already exists in tenant "+d.Tenant)
	case errors.Is(err, tenancy.ErrNoQuota):
		return refuse(AdoptCheckRefused, "adopt networks: "+a.OldID+" needs a node quota for tenant "+d.Tenant+" on each member node (set-node-quota)")
	case errors.Is(err, tenancy.ErrNetworkLimit):
		return refuse(AdoptCheckRefused, "adopt networks: "+a.OldID+" is over the network limit of a member node")
	case err != nil:
		return refuse(AdoptCheckRefused, "adopt networks: "+a.OldID+" does not fit this cluster's network rules (pools, overlap, members)")
	}
	native, err := newManagedNetworkSources(s, next, d.Tenant, d.Name)
	if err != nil {
		return refuse(AdoptCheckRefused, "adopt networks: "+a.OldID+" has no managed network sources here")
	}
	return next, native, nil, state.Applied
}

// AdoptedNetworks lists the networks registered from an export, by old ID.
func (p Policy) AdoptedNetworks(s state.State) (map[string]AdoptedItem, error) {
	out := map[string]AdoptedItem{}
	r, err := p.Resources(s)
	if err != nil {
		return nil, err
	}
	for _, v := range r.Networks.AdoptedNetworks() {
		out[v.Adopted.OldID] = AdoptedItem{Digest: v.Adopted.ExportDigest, NewID: v.Tenant + "/" + v.Name}
	}
	return out, nil
}
