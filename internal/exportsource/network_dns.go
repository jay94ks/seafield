// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/network/services"
)

// NetworkDNSFact is one network's DNS setting of the old cluster: the policy a
// tenant set (zone, TTLs, own upstreams, the names added by hand, the limits)
// and the revision of the stored object.
type NetworkDNSFact struct {
	Tenant, Network string
	Revision        uint64
	Policy          services.ManagedDNSPolicy
}

// NetworkDNSData is the Data of a "network-dns" item: the definition the new
// cluster's adopt applies as the same configure change an administrator sends,
// with no cluster, principal or readiness (the new cluster makes those). The
// app registrations are not here: they come from the apps once they run.
type NetworkDNSData struct {
	Tenant, Network string
	Policy          services.ManagedDNSPolicy
}

// NetworkDNS converts the settings into records, by "<tenant>/<network>".
func NetworkDNS(all []NetworkDNSFact) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, f := range all {
		key := services.ManagedDNSKey(f.Tenant, f.Network)
		if key == "" {
			return nil, fmt.Errorf("exportsource: the DNS setting of network %q of tenant %q has an invalid name", f.Network, f.Tenant)
		}
		if f.Policy.Upstreams == nil {
			f.Policy.Upstreams = []netip.AddrPort{}
		}
		raw, err := json.Marshal(NetworkDNSData{Tenant: f.Tenant, Network: f.Network, Policy: f.Policy})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: f.Tenant + "/" + f.Network, OldRevision: max(f.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
