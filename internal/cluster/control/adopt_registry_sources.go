// SPDX-License-Identifier: Apache-2.0

package control

import (
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// AdoptTenantRegistrySourcesAction switches off, for one tenant, the cluster
// registries it had switched off in an older cluster (kind "registries" with
// Type "sources-off"). Its payload is exportbundle.Adoption, and it answers a
// second import as adoptSettingCheck says.
const AdoptTenantRegistrySourcesAction = "adopt-tenant-registry-sources"

// TenantRegistrySourcesPrefix starts the OldID of a "sources-off" item; the
// tenant follows.
const TenantRegistrySourcesPrefix = "sources-off/"

// TenantRegistrySourcesAdoption is the Data of a "sources-off" item.
type TenantRegistrySourcesAdoption struct {
	Type     string
	Tenant   string
	Disabled []string
}

// adoptTenantRegistrySources applies one item to the book. A listed registry
// need not exist here: the old cluster keeps one it has since deleted, and an
// off entry only keeps a later registry of that ID unused.
func (p Policy) adoptTenantRegistrySources(s state.State, users access.Catalog, op UserOperation) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(op.Change, "registries")
	if code != state.Applied {
		return refused, code
	}
	tenant, ok := strings.CutPrefix(a.OldID, TenantRegistrySourcesPrefix)
	if !ok || !validID(tenant) {
		return state.RefuseCode(AdoptDigestMismatch, "adopt registries: "+a.OldID+" does not name a tenant's switched-off sources")
	}
	var d TenantRegistrySourcesAdoption
	removal := len(a.Data) == 0
	if !removal {
		if !strictAdoptData(a.Data, &d) || d.Type != "sources-off" || d.Tenant != tenant || len(d.Disabled) == 0 || len(d.Disabled) > maxTenantRegistrySources {
			return state.RefuseCode(AdoptDigestMismatch, "adopt registries: the item's data is not the switched-off sources of "+a.OldID)
		}
		for i, ref := range d.Disabled {
			if !validClusterSourceRef(ref) || i > 0 && d.Disabled[i-1] >= ref {
				return state.RefuseCode(AdoptCheckRefused, "adopt registries: "+a.OldID+" lists "+ref+", which is not a sorted, distinct cluster registry reference")
			}
		}
	}
	disk, err := p.tenantRegistrySources(s)
	if err != nil {
		return nil, state.Invalid
	}
	old := disk.Records[tenant]
	i := slices.IndexFunc(disk.Adopted, func(r settingProvenance) bool { return r.Target == tenant })
	var rec *adoptedSetting
	if i >= 0 {
		// Taking back what was already switched on again only drops the record
		// of the adoption.
		changed := writtenDigest(old.Disabled) != disk.Adopted[i].Written && !(removal && len(old.Disabled) == 0)
		rec = disk.Adopted[i].record(changed)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the switched-off registry sources of the tenant "+tenant)
	switch {
	case verdict == settingRefused:
		return w, code
	case verdict == settingNew && len(old.Disabled) != 0:
		return state.RefuseCode(AdoptExists, "adopt registries: the tenant "+tenant+" already has switched-off sources")
	}
	if !removal {
		if t, ok := users.Tenant(tenant); !ok || t.Phase != access.TenantActive {
			return state.RefuseCode(AdoptCheckRefused, "adopt registries: the tenant "+tenant+" of "+a.OldID+" is not adopted or not active")
		}
	}
	records := maps.Clone(disk.Records)
	if records == nil {
		records = map[string]TenantRegistrySources{}
	}
	disk.Revision++
	disk.Adopted = slices.Clone(disk.Adopted)
	if i >= 0 {
		disk.Adopted = slices.Delete(disk.Adopted, i, i+1)
	}
	if removal {
		delete(records, tenant)
	} else {
		records[tenant] = TenantRegistrySources{Revision: disk.Revision, Disabled: d.Disabled}
		disk.Adopted = append(disk.Adopted, provenanceOf(a, tenant, d.Disabled))
	}
	disk.Records = records
	disk.Last = &TenantRegistrySourcesLast{Origin: op, Tenant: tenant, From: old.Revision, To: disk.Revision}
	return p.writeTenantRegistrySources(s, disk)
}

// AdoptedTenantRegistrySources lists the tenants' switched-off sources
// registered from an export, by old ID.
func (p Policy) AdoptedTenantRegistrySources(s state.State) (map[string]AdoptedItem, error) {
	disk, err := p.tenantRegistrySources(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, r := range disk.Adopted {
		out[r.OldID] = AdoptedItem{Digest: r.ExportDigest, NewID: r.Target}
	}
	return out, nil
}
