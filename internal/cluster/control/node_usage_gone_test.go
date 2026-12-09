// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/observability"
)

// A deleted tenant's old usage report no longer shows as a stale row in
// node tenants; a fresh report of it (containers still running) does.
func TestNodeTenantUsageDropsDeletedTenantStaleRows(t *testing.T) {
	f, _, d := managedDNSProjectionFixture(t)
	now := uint64(10_000_000)
	old := observability.Report{At: 1, Usage: &observability.Usage{Tenant: "gone", Complete: true}}
	rows, err := f.p.nodeTenantUsage(f.s, "node-a", map[string]observability.Report{"old": old}, "", now)
	if err != nil {
		t.Fatal(err)
	}
	var live bool
	for _, row := range rows {
		if row.Tenant == "gone" {
			t.Fatalf("deleted tenant row kept: %+v", row)
		}
		live = live || row.Tenant == d.Tenant
	}
	if !live {
		t.Fatalf("live tenant row dropped: %+v", rows)
	}
	fresh := observability.Report{At: now, Usage: &observability.Usage{Tenant: "gone", Containers: 1, Complete: true}}
	rows, err = f.p.nodeTenantUsage(f.s, "node-a", map[string]observability.Report{"fresh": fresh}, "", now)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Tenant == "gone" {
			return
		}
	}
	t.Fatalf("fresh usage of a deleted tenant hidden: %+v", rows)
}
