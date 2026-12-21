// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

// An entry copied by value and given another Inventory reads that
// Inventory's claims and plan, not the views made for the old one.
func TestEntryViewsFollowTheInventory(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "docker")
	apps, err := f.p.readOnlyApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry := apps.entries[appKey("tenant", "source-app")]
	if entry.views == nil || len(entry.readClaims()) == 0 {
		t.Fatal("fixture entry has no views or claims")
	}
	if _, ok := entry.readPlan(); !ok {
		t.Fatal("fixture entry has no active plan")
	}
	other, err := deployment.NewInventory(f.p.Cluster, "tenant", "source-app", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	entry.Inventory = other
	if len(entry.readClaims()) != 0 {
		t.Fatal("claims of the old Inventory")
	}
	if _, ok := entry.readPlan(); ok {
		t.Fatal("plan of the old Inventory")
	}
}
