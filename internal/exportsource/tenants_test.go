// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

func TestTenantsCarryOnlyWhatAdoptTakes(t *testing.T) {
	recs, err := Tenants([]access.Tenant{
		{ID: "shop", Revision: 7, Enabled: true, Phase: access.TenantActive, AllowedNodes: []string{"b", "a"}, ImageSources: []access.TrustRule{{Registry: "docker.io", Repository: "**"}}},
		{ID: "gone", Revision: 9, Phase: access.TenantDeleted},
	})
	if err != nil || len(recs) != 1 || recs[0].OldID != "shop" || recs[0].OldRevision != 7 {
		t.Fatalf("recs=%+v err=%v", recs, err)
	}
	d := string(recs[0].Data)
	if d != `{"ID":"shop","AllowedNodes":["a","b"],"ImageSources":[{"Registry":"docker.io","Repository":"**"}]}` {
		t.Fatalf("data = %s", d)
	}
	for _, bad := range []string{"Revision", "Phase", "Retirement", "Enabled"} {
		if strings.Contains(d, bad) {
			t.Fatalf("%s leaked into Data", bad)
		}
	}
}

func TestTenantsRefuseOnesTheNewClusterWouldMisstate(t *testing.T) {
	for name, ten := range map[string]access.Tenant{
		"retiring": {ID: "r", Enabled: true, Phase: access.TenantRetiring},
		"disabled": {ID: "d", Enabled: false, Phase: access.TenantActive},
	} {
		if _, err := Tenants([]access.Tenant{ten}); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}
