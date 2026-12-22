// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// NetworkJoin adds one server to an existing TUN network (join-tun-network).
// The other members keep their reservations and native sources; only their
// tunnel route sets are rewritten in place.
type NetworkJoin struct {
	Tenant, Name string
	Member       tenancy.TUNNode
}

// NetworkToggleSet turns one toggle of a TUN network on or off
// (set-network-toggle). Expected is the networks revision. No native source
// changes: the device is the same whatever the toggles are.
type NetworkToggleSet struct {
	Tenant, Name string
	Toggle       tenancy.NetworkToggle
	On           bool
}

// NetworkPacketQueueSet sets one TUN network's own packet queue on every
// member in place (set-network-packet-queue); nil PacketQueue clears it.
// Expected is the networks revision. No native source is rewritten: each
// member's TUN reads the new queue from the catalog.
type NetworkPacketQueueSet struct {
	Tenant, Name string
	PacketQueue  *tenancy.PacketQueue `json:",omitempty"`
}

// NetworkTransitSet sets one TUN network's relay setting on every member in
// place (set-network-transit); nil Transit turns it off. Expected is the
// networks revision. It only chooses among relays an administrator's transit
// permit already names for the network.
type NetworkTransitSet struct {
	Tenant, Name string
	Transit      *tenancy.NetworkTransit `json:",omitempty"`
}

// joinManagedNetworkSources writes the joiner's sources and rewrites every
// other member's tunnel source in place (same object and generation), so its
// node changes routes under the same device. No existing bridge is written.
func joinManagedNetworkSources(s state.State, networks tenancy.Networks, tenant, name, node string) (map[string][]byte, error) {
	rows, err := networks.TUNSources(tenant, name)
	if err != nil {
		return nil, err
	}
	writes := map[string][]byte{}
	for _, row := range rows {
		if row.Tunnel == nil {
			return nil, ErrCatalog
		}
		if row.Network.Node == node {
			if s.Object(row.BridgeKey).Present || s.Object(row.TunnelKey).Present {
				return nil, ErrCatalog
			}
			writes[row.BridgeKey], _ = json.Marshal(row.Bridge)
		} else if !s.Object(row.BridgeKey).Present || !s.Object(row.TunnelKey).Present {
			return nil, ErrCatalog
		}
		writes[row.TunnelKey], _ = json.Marshal(row.Tunnel)
	}
	return writes, nil
}

// leaveNetwork retires one drained member (leave-tun-network) on its own
// signed closure. Its Bridge and TUN sources are withdrawn and archived as
// closed; every other member keeps its reservation, Bridge and device, and
// only its TUN route set is rewritten in place.
func (p Policy) leaveNetwork(s state.State, c access.Catalog, r Resources, op UserOperation) (tenancy.Networks, map[string][]byte, error) {
	var proof tenancy.NetworkClosure
	if canonical(op.Change.Payload, &proof) != nil {
		return r.Networks, nil, access.ErrInvalid
	}
	return p.leaveMember(s, r, proof, op.Change.Expected, func(a services.Authority, sources []services.RetiredNativeSource) (services.Authority, tenancy.Networks, error) {
		return a.LeaveTUN(c, r.Networks, op.Change.Principal, proof, sources)
	})
}

// leaveMember is the leave both a user's leave-tun-network and a system
// network member's own report take: leave retires the member in the address
// authority.
func (p Policy) leaveMember(s state.State, r Resources, proof tenancy.NetworkClosure, expected uint64, leave func(services.Authority, []services.RetiredNativeSource) (services.Authority, tenancy.Networks, error)) (tenancy.Networks, map[string][]byte, error) {
	v, ok := r.Networks.Network(proof.Tenant, proof.Network)
	if !ok || v.Logical == "" || !v.Draining || v.Revision != expected {
		return r.Networks, nil, ErrCatalog
	}
	var sources []services.RetiredNativeSource
	for _, kind := range []string{"bridge", "tun"} {
		key := (tenancy.SourceIdentity{Kind: kind, Tenant: v.Tenant, Network: v.Logical, Node: v.Node}).Key()
		o := s.Object(key)
		if !o.Present {
			return r.Networks, nil, ErrCatalog
		}
		source := services.RetiredNativeSource{Key: key, Generation: o.Generation, Revision: o.Revision}
		if kind == "bridge" {
			b, err := network.DecodeBridge(o.Value)
			if err != nil || !b.Lifecycle.Drain {
				return r.Networks, nil, ErrCatalog
			}
			b.Lifecycle = schema.Lifecycle{}
			source.Bridge = &b
		} else {
			t, err := network.DecodeTunnel(o.Value)
			if err != nil || !t.Lifecycle.Drain {
				return r.Networks, nil, ErrCatalog
			}
			t.Lifecycle = schema.Lifecycle{}
			source.Tunnel = &t
		}
		sources = append(sources, source)
	}
	members := 0
	for _, m := range r.Networks.AllNetworks() {
		if m.Tenant == v.Tenant && m.Logical == v.Logical {
			members++
		}
	}
	if members == 1 && !v.System {
		// The last member leaving deletes the network: its DNS must be off
		// first, as for a reconfigure to no members.
		policies, err := p.ManagedDNS(s)
		if err != nil || policies[services.ManagedDNSKey(v.Tenant, v.Logical)].Definition.Policy.Enabled {
			return r.Networks, nil, ErrCatalog
		}
	}
	projection, err := p.ProjectResources(s)
	if err != nil {
		return r.Networks, nil, err
	}
	authority, err := projection.addressAuthority(p.Cluster)
	if err != nil {
		return r.Networks, nil, err
	}
	authority, next, err := leave(authority, sources)
	if err != nil || r.Quotas.ValidateNetworks(next) != nil {
		if err == nil {
			err = ErrCatalog
		}
		return r.Networks, nil, err
	}
	writes, err := p.networkTransitionWrites(s, authority, next, v.Tenant, v.Logical, false)
	if err != nil {
		return r.Networks, nil, err
	}
	for _, source := range sources {
		writes[source.Key] = nil
	}
	if members == 1 {
		return next, writes, nil
	}
	rows, err := next.TUNSources(v.Tenant, v.Logical)
	if err != nil {
		return r.Networks, nil, err
	}
	for _, row := range rows {
		o := s.Object(row.TunnelKey)
		if row.Tunnel == nil || !o.Present {
			return r.Networks, nil, ErrCatalog
		}
		// A staying member keeps its own lifecycle: one already drained (a
		// network delete drains every member before they leave) stays
		// drained with the new peer list.
		current, err := network.DecodeTunnel(o.Value)
		if err != nil {
			return r.Networks, nil, ErrCatalog
		}
		t := *row.Tunnel
		t.Lifecycle = current.Lifecycle
		writes[row.TunnelKey], _ = json.Marshal(t)
	}
	return next, writes, nil
}

// networkInUse names the first app (by reference key) whose accepted
// reference still holds the member (tenant, id): the member is the app's
// own server's share of the network. Draining it would break that
// reference, so the app goes down first. Another member's drain does not
// touch it (deployment.NetworkReference.HeldSources).
func networkInUse(cluster [32]byte, s state.State, tenant, id string) string {
	objects := s.Objects("network/reference/" + tenant + "/")
	keys := make([]string, 0, len(objects))
	for key, o := range objects {
		if o.Present {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		g, err := deployment.DecodeGoalResources(cluster, key, objects[key])
		if err != nil || g.Goal.Kind != "network-ref" || g.Goal.Lifecycle != nil && g.Goal.Lifecycle.Drain {
			continue
		}
		var ref deployment.NetworkReference
		if json.Unmarshal(g.Goal.Config, &ref) == nil && ref.Tenant == tenant && ref.Network == id {
			return g.Goal.App
		}
	}
	return ""
}

// networkInUseRefusal is the committed reason for networkInUse; it names
// only committed values, so every replica gives the same one.
func networkInUseRefusal(v tenancy.Network, app string) (map[string][]byte, state.Code) {
	name := v.Logical
	if name == "" {
		name = v.ID
	}
	return state.Refuse(fmt.Sprintf("NETWORK_IN_USE: app %s uses network %s on server %s; take the app down first", app, name, v.Node))
}
