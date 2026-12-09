// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/images"
)

func TestTenantTurnsAClusterRegistryOffAndBackOn(t *testing.T) {
	f, _ := registryFixture(t)
	mirror := images.Source{ID: "mirror", Authority: "ghcr.io", Repository: "**", Enabled: true, Auth: "none"}
	f.apply("admin", "put-external-registry", 0, ExternalRegistryPut{mirror}, state.Applied)
	image, err := access.PinImage("ghcr.io/team/app@sha256:" + strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	off := TenantRegistrySourcesChange{Tenant: "tenant", Disable: []string{"external/mirror"}}

	f.apply("manager", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "tenant", Disable: []string{"external/none"}}, state.NotMet)  // no such cluster registry
	f.apply("manager", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "tenant", Enable: []string{"external/mirror"}}, state.NotMet) // not off
	f.apply("manager", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "tenant", Disable: []string{"mirror"}}, state.Invalid)
	f.apply("manager", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "tenant", Disable: []string{"external/mirror"}, Enable: []string{"external/mirror"}}, state.Invalid)
	f.apply("manager", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "tenant"}, state.Invalid)
	f.apply("manager", TenantRegistrySourcesAction, 0, off, state.Applied)
	f.apply("manager", TenantRegistrySourcesAction, 0, off, state.ConditionFailed) // stale revision

	record, err := f.p.TenantRegistrySources(f.s, "tenant")
	if err != nil || record.Revision != 1 || !record.Off("external/mirror") {
		t.Fatal(record, err)
	}
	// Off: chosen and refused, never an anonymous fallback.
	if selected, err := f.p.ExternalRegistryForImage(f.s, "tenant", image); err == nil || selected != nil {
		t.Fatal("an off cluster registry was used", selected, err)
	}
	if selected, err := f.p.ExternalRegistryForImage(f.s, "other", image); err != nil || selected == nil || selected.ID != "mirror" {
		t.Fatal("another workspace lost the cluster registry", selected, err)
	}
	rows, _, err := f.p.ExternalRegistryPage(f.s, f.sessions["manager"], 2, "tenant", "")
	if err != nil || len(rows) != 1 || !rows[0].Disabled {
		t.Fatal("workspace page does not show the registry off", rows, err)
	}
	if rows, _, err = f.p.ExternalRegistryPage(f.s, f.sessions["admin"], 2, "", ""); err != nil || len(rows) != 1 || rows[0].Disabled || rows[0].TenantsOff != 1 {
		t.Fatal("the cluster page shows a workspace's switch, or not how many turned it off", rows, err)
	}

	f.apply("manager", TenantRegistrySourcesAction, 1, TenantRegistrySourcesChange{Tenant: "tenant", Enable: []string{"external/mirror"}}, state.Applied)
	if rows, _, err = f.p.ExternalRegistryPage(f.s, f.sessions["admin"], 2, "", ""); err != nil || len(rows) != 1 || rows[0].TenantsOff != 0 {
		t.Fatal("count after back on", rows, err)
	}
	if record, err = f.p.TenantRegistrySources(f.s, "tenant"); err != nil || record.Revision != 0 || len(record.Disabled) != 0 {
		t.Fatal("back on did not drop the record", record, err)
	}
	if selected, err := f.p.ExternalRegistryForImage(f.s, "tenant", image); err != nil || selected == nil || selected.ID != "mirror" {
		t.Fatal("back on did not restore the registry", selected, err)
	}
}
