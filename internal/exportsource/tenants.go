// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// TenantData is the Data of a tenant item: what the new cluster's adopt takes
// to make the tenant Active. Revision, phase, retirement and the enabled flag
// are not carried; the new cluster decides them.
type TenantData struct {
	ID           string
	AllowedNodes []string
	ImageSources []access.TrustRule
}

// Tenants converts the old catalog's tenants. A deleted tenant is a tombstone
// and is dropped. A tenant that is retiring or disabled is not exported: the
// new cluster would silently make it Active, so the operator finishes or
// restores it in the old cluster first.
func Tenants(all []access.Tenant) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, t := range all {
		if t.Phase == access.TenantDeleted {
			continue
		}
		if t.Phase != access.TenantActive || !t.Enabled {
			return nil, fmt.Errorf("exportsource: tenant %s is %s: finish its retirement or enable it before the export", t.ID, tenantState(t))
		}
		d := TenantData{ID: t.ID, AllowedNodes: slices.Clone(t.AllowedNodes), ImageSources: slices.Clone(t.ImageSources)}
		sort.Strings(d.AllowedNodes)
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: t.ID, OldRevision: max(t.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

func tenantState(t access.Tenant) string {
	if t.Phase != access.TenantActive {
		return string(t.Phase)
	}
	return "disabled"
}
