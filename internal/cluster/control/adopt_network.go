// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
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
	phase, err := p.StandbyPhase(s)
	if err != nil {
		return r.Networks, nil, nil, state.Invalid
	}
	// While the cluster still waits (control/standby) no node has made an
	// interface or an address for an adopted network, so it can be replaced or
	// taken away whole; after the switch only the ordinary drain and retire can.
	whole := phase == StandbyWaiting
	if a.Replaces != "" && len(a.Data) == 0 {
		tenant, name, ok := splitNetworkID(a.OldID)
		if !ok {
			return refuse(AdoptDigestMismatch, "adopt networks: the item's data is not the network "+a.OldID)
		}
		if !whole {
			return refuse(AdoptCheckRefused, "adopt networks: the network "+a.OldID+" is gone from the later export, but an import does not remove a network once the cluster has switched out of standby (its members' interfaces and addresses are on the nodes): drain and retire it with the network commands, then import again")
		}
		// The ordinary removal refuses while the network's DNS policy is on;
		// an import takes the DNS item away first (later kinds are removed
		// first), so a policy still on means that item did not come.
		policies, err := p.ManagedDNS(s)
		if err != nil {
			p.note("adopt networks: the DNS policies cannot be read: " + err.Error())
			return refuse(AdoptCheckRefused, "adopt networks: the DNS policies of "+a.OldID+" cannot be read")
		}
		if policies[services.ManagedDNSKey(tenant, name)].Definition.Policy.Enabled {
			return refuse(AdoptCheckRefused, "adopt networks: the network "+a.OldID+" is gone from the later export, but its DNS policy is still on: the item network-dns of "+a.OldID+" has to be removed first")
		}
		old, err := r.Networks.TUNSources(tenant, name)
		if err != nil {
			return refuse(AdoptCheckRefused, "adopt networks: "+a.OldID+" has no managed network sources here")
		}
		next, err := r.Networks.RemoveAdoptedNetwork(c, op.Session.User, tenant, name, a.Replaces, ^uint64(0))
		if reason, denied := p.wholeNetworkRefusal(s, r, a.OldID, err); denied {
			return r.Networks, nil, nil, state.Forbidden
		} else if reason != "" {
			return refuse(AdoptCheckRefused, reason)
		}
		return next, sourceRowDeletes(old), nil, state.Applied
	}
	var d NetworkAdoption
	if !strictAdoptData(a.Data, &d) || a.OldID != d.Tenant+"/"+d.Name {
		return refuse(AdoptDigestMismatch, "adopt networks: the item's data is not the network "+a.OldID)
	}
	status := r.Networks.AdoptStatus(d.Tenant, d.Name, a.Digest)
	switch {
	case status == "same":
		return refuse(AdoptAlready, "adopt networks: "+a.OldID+" is already adopted from this export")
	case status == "other" && a.Replaces == "":
		return refuse(AdoptExists, "adopt networks: a network "+d.Name+" already exists in tenant "+d.Tenant)
	case status == "none" && a.Replaces != "":
		return refuse(AdoptCheckRefused, "adopt networks: the network "+a.OldID+" names an adoption it replaces, but none is recorded")
	}
	if t, ok := c.Tenant(d.Tenant); !ok || t.Phase == access.TenantDeleted {
		return refuse(AdoptCheckRefused, "adopt networks: the tenant "+d.Tenant+" of "+a.OldID+" is not adopted yet")
	}
	definition := tenancy.TUNDefinition{Tenant: d.Tenant, Name: d.Name, GatewayMode: d.GatewayMode, Toggles: d.Toggles, PacketQueue: d.PacketQueue}
	if definition.GatewayMode == "" {
		definition.GatewayMode = network.ManagedGatewayMode
	}
	for _, m := range d.Members {
		// A member is named by the id of the old cluster's node, which becomes
		// the id of the node adopted for it.
		ids, missing, err := p.NewNodeIDs(s, []string{m.Node})
		if err != nil {
			return r.Networks, nil, nil, state.Invalid
		}
		if missing != "" {
			return refuse(AdoptCheckRefused, "adopt networks: the network "+a.OldID+" names the old node "+missing+", which was not re-registered")
		}
		owner, err := p.workNodeOwner(s, ids[0])
		if err != nil {
			return refuse(AdoptCheckRefused, "adopt networks: the node "+m.Node+" of "+a.OldID+" has not joined this cluster")
		}
		definition.Members = append(definition.Members, tenancy.TUNNode{Node: ids[0], Owner: owner, Pools: slices.Clone(m.Pools)})
	}
	from := tenancy.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision}
	if a.Replaces != "" {
		// The toggles and packet queue change in place; the network's native
		// sources stay as they are (neither is part of them).
		next, err := r.Networks.ReplaceAdoptedTUN(c, r.Quotas, op.Session.User, definition, a.Replaces, from)
		switch {
		case errors.Is(err, access.ErrDenied):
			return r.Networks, nil, nil, state.Forbidden
		case errors.Is(err, access.ErrNotAdopted):
			return refuse(AdoptCheckRefused, "adopt networks: the network "+a.OldID+" does not replace the adoption recorded for it")
		case errors.Is(err, access.ErrOlderExport):
			return refuse(AdoptCheckRefused, "adopt networks: the network "+a.OldID+" is older than the adoption recorded for it")
		case errors.Is(err, access.ErrChangedHere):
			return refuse(AdoptCheckRefused, "adopt networks: the network "+a.OldID+" was changed in this cluster since it was adopted (members, toggles or packet queue); it is not overwritten")
		case errors.Is(err, tenancy.ErrNotInPlace) && whole:
			old, e := r.Networks.TUNSources(d.Tenant, d.Name)
			if e != nil {
				return refuse(AdoptCheckRefused, "adopt networks: "+a.OldID+" has no managed network sources here")
			}
			next, err = r.Networks.ReplaceAdoptedNetworkWhole(c, r.Quotas, op.Session.User, definition, a.Replaces, from)
			if reason, denied := p.wholeNetworkRefusal(s, r, a.OldID, err); denied {
				return r.Networks, nil, nil, state.Forbidden
			} else if reason != "" {
				return refuse(AdoptCheckRefused, reason)
			}
			rows, e := newReplacedNetworkSources(next, d.Tenant, d.Name, old)
			if e != nil {
				return refuse(AdoptCheckRefused, "adopt networks: "+a.OldID+" has no managed network sources here")
			}
			return next, rows, nil, state.Applied
		case errors.Is(err, tenancy.ErrNotInPlace):
			return refuse(AdoptCheckRefused, "adopt networks: the network "+a.OldID+" differs from the adopted one in a pool, a member or the gateway mode, which is not changed in place once the cluster has switched out of standby: drain and retire it with the network commands, then import again")
		case err != nil:
			return refuse(AdoptCheckRefused, "adopt networks: "+a.OldID+" does not fit this cluster's network rules (toggles, packet queue)")
		}
		return next, nil, nil, state.Applied
	}
	next, err := r.Networks.AdoptTUN(c, r.Quotas, op.Session.User, definition, from)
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

// wholeNetworkRefusal says why a whole removal or replacement of an adopted
// network (next, or err) is refused, naming the network, or that the signer may
// not do it. An empty reason and no denial is a go-ahead, and then nothing
// else of this cluster may still name the network: an app attached to it, in
// the projection of the new networks, stops the item.
func (p Policy) wholeNetworkRefusal(s state.State, r Resources, id string, err error) (reason string, denied bool) {
	switch {
	case errors.Is(err, access.ErrDenied):
		return "", true
	case errors.Is(err, access.ErrNotAdopted):
		return "adopt networks: the network " + id + " does not replace the adoption recorded for it", false
	case errors.Is(err, access.ErrOlderExport):
		return "adopt networks: the network " + id + " is older than the adoption recorded for it", false
	case errors.Is(err, access.ErrChangedHere):
		return "adopt networks: the network " + id + " was changed in this cluster since it was adopted (members, toggles or packet queue); it is not overwritten", false
	case errors.Is(err, tenancy.ErrAttached):
		return "adopt networks: the network " + id + " is still used by a route or a bridge of this cluster: remove those first, then import again", false
	case err != nil:
		return "adopt networks: " + id + " does not fit this cluster's network rules (pools, overlap, members)", false
	}
	view, e := p.ProjectResources(s)
	if e != nil {
		return "adopt networks: the apps of this cluster cannot be read to check the network " + id, false
	}
	tenant, name, _ := splitNetworkID(id)
	ids := map[string]bool{name: true}
	for _, v := range r.Networks.AllNetworks() {
		if v.Tenant == tenant && v.Logical == name {
			ids[v.ID] = true
		}
	}
	if key, attached := attachedGoal(view.Goals, tenant, ids, name); attached {
		return "adopt networks: the app goal " + key + " of this cluster is still attached to the network " + id + ": remove or change the app first, in the same export (apps are removed before networks), then import again", false
	}
	return "", false
}

// attachedGoal is the key of a goal that holds a reference to the logical
// network name of tenant (ids: its name and the ids of its members), a goal
// that is not draining.
func attachedGoal(goals map[string]deployment.GoalResources, tenant string, ids map[string]bool, name string) (string, bool) {
	for key, goal := range goals {
		if goal.Goal.Kind != "network-ref" || goal.Goal.Lifecycle != nil && goal.Goal.Lifecycle.Drain {
			continue
		}
		var ref deployment.NetworkReference
		if canonical(goal.Goal.Config, &ref) == nil && ref.Tenant == tenant && (ids[ref.Network] || ref.ManagedName == name) {
			return key, true
		}
	}
	return "", false
}
