// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// VirtualAppData is the Data of a "virtual-apps" item: one declaration with
// the old cluster's node ids, which the new cluster's adopt replaces with the
// ids of the nodes it registered for them.
type VirtualAppData struct {
	Tenant, App string
	Network     string
	Pool        string
	Users       []string
	Gateways    []string
	Anchors     []string
	Egress      []string `json:",omitempty"`
}

// VPNAddressData is the Data of a "vpn-addresses" item: one reservation. The
// address is in the key holder's configuration file, so it comes over as it
// is, with the pool it was drawn from.
type VPNAddressData struct {
	Tenant, App string
	User        string
	Credential  string
	Pool        string
	Address     string
}

// VirtualApps converts the virtual apps of the live tenants. OldID is
// "<tenant>/<app>".
func VirtualApps(b control.VirtualApps, live map[string]bool) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, v := range b.Apps {
		if !live[v.Tenant] {
			continue
		}
		raw, err := json.Marshal(VirtualAppData{Tenant: v.Tenant, App: v.App, Network: v.Network, Pool: v.Pool, Users: v.Users, Gateways: v.Gateways, Anchors: v.Anchors, Egress: v.Egress})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: v.Tenant + "/" + v.App, OldRevision: max(v.Revision, 1), Data: raw})
	}
	slices.SortFunc(out, func(x, y exportbundle.Record) int { return cmp.Compare(x.OldID, y.OldID) })
	return out, nil
}

// VPNAddresses converts the reserved addresses of the live tenants. OldID is
// "<tenant>/<app>/<user>/<credential>".
func VPNAddresses(b control.VPNAddresses, live map[string]bool) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, a := range b.Addresses {
		if !live[a.Tenant] {
			continue
		}
		pool, ok := b.Pool(a.Tenant, a.App)
		if !ok {
			return nil, control.ErrCatalog
		}
		raw, err := json.Marshal(VPNAddressData{Tenant: a.Tenant, App: a.App, User: a.User, Credential: a.Credential, Pool: pool.Prefix, Address: a.Address})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: a.Tenant + "/" + a.App + "/" + a.User + "/" + a.Credential, OldRevision: max(a.Revision, 1), Data: raw})
	}
	slices.SortFunc(out, func(x, y exportbundle.Record) int { return cmp.Compare(x.OldID, y.OldID) })
	return out, nil
}
