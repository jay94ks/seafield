// SPDX-License-Identifier: Apache-2.0

// Package exportsource turns the old cluster's committed state into the
// exportbundle records of each kind (devel next-version/export-import.md
// section 10): for every fact, the input the new cluster's create command takes,
// without any secret and without the old cluster's owner keys, tunnel
// addresses or revisions. It runs in the 0.1.2.44 sfcli on a snapshot that
// stays in memory.
package exportsource

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// NetworkData is a TUN network as the new cluster's create-tun-network takes it
// (tenancy.TUNDefinition there, section 10.1): the owner key and the tunnel
// addresses of a member are the new cluster's to fill in.
type NetworkData struct {
	Tenant, Name string
	Members      []NetworkMember
	GatewayMode  string                  `json:",omitempty"`
	Toggles      []tenancy.NetworkToggle `json:",omitempty"`
	PacketQueue  *tenancy.PacketQueue    `json:",omitempty"`
}

// NetworkMember is one node's part of a network.
type NetworkMember struct {
	Node  string
	Pools []tenancy.Subnet
}

// Networks groups the TUN members of the old cluster into one record per
// logical network: OldID is "<tenant>/<name>", OldRevision the highest member
// revision. The system network is the new cluster's own and is skipped. A
// network that is not a TUN member (no logical name) has no new form: it fails
// the export instead of being left out, so nothing is forgotten silently.
func Networks(all []tenancy.Network) ([]exportbundle.Record, error) {
	type key struct{ tenant, name string }
	groups := map[key][]tenancy.Network{}
	for _, v := range all {
		if v.System {
			continue
		}
		if v.Logical == "" {
			return nil, fmt.Errorf("exportsource: network %s/%s on %s is not a TUN network and has no form in the new cluster", v.Tenant, v.ID, v.Node)
		}
		k := key{v.Tenant, v.Logical}
		groups[k] = append(groups[k], v)
	}
	keys := make([]key, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].tenant != keys[j].tenant {
			return keys[i].tenant < keys[j].tenant
		}
		return keys[i].name < keys[j].name
	})
	var out []exportbundle.Record
	for _, k := range keys {
		members := groups[k]
		slices.SortFunc(members, func(a, b tenancy.Network) int {
			switch {
			case a.Node < b.Node:
				return -1
			case a.Node > b.Node:
				return 1
			}
			return 0
		})
		d := NetworkData{Tenant: k.tenant, Name: k.name, GatewayMode: members[0].GatewayMode, Toggles: members[0].Toggles, PacketQueue: members[0].PacketQueue}
		var revision uint64
		for _, m := range members {
			if m.GatewayMode != d.GatewayMode || !slices.Equal(m.Toggles, d.Toggles) || !samePacketQueue(m.PacketQueue, d.PacketQueue) {
				return nil, fmt.Errorf("exportsource: members of network %s/%s disagree on gateway mode, toggles or packet queue", k.tenant, k.name)
			}
			d.Members = append(d.Members, NetworkMember{Node: m.Node, Pools: slices.Clone(m.Pools)})
			revision = max(revision, m.Revision)
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: k.tenant + "/" + k.name, OldRevision: revision, Data: raw})
	}
	return out, nil
}

func samePacketQueue(a, b *tenancy.PacketQueue) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
