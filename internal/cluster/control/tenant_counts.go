// SPDX-License-Identifier: Apache-2.0

package control

import "github.com/jay94ks/seafield/internal/cluster/state"

// TenantCounts is how many of each thing a tenant has.
type TenantCounts struct{ Apps, Networks, Volumes int }

// TenantCounts counts the deployed apps, networks and volumes of every tenant
// that has one, from one view. The rows counted are those the app, network and
// volume lists show; a deleted volume is not counted.
func (p Policy) TenantCounts(s state.State) (map[string]TenantCounts, error) {
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return nil, err
	}
	volumes, err := p.readOnlyVolumes(s)
	if err != nil {
		return nil, err
	}
	resources, err := p.Resources(s)
	if err != nil {
		return nil, err
	}
	out := map[string]TenantCounts{}
	add := func(tenant string, f func(*TenantCounts)) {
		c := out[tenant]
		f(&c)
		out[tenant] = c
	}
	for _, e := range apps.appEntries {
		if e.Standalone == nil {
			add(e.Inventory.Scope().Tenant, func(c *TenantCounts) { c.Apps++ })
		}
	}
	for _, n := range resources.Networks.All() {
		add(n.Tenant, func(c *TenantCounts) { c.Networks++ })
	}
	for _, v := range volumes.listed() {
		if v.Phase != "Deleted" {
			add(v.Scope.Tenant, func(c *TenantCounts) { c.Volumes++ })
		}
	}
	return out, nil
}
