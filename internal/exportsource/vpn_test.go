// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestVPNBooksBecomeItemsOfLiveTenants(t *testing.T) {
	live := map[string]bool{"t": true}
	apps, err := VirtualApps(control.VirtualApps{Apps: []control.VirtualApp{
		{Tenant: "gone", App: "v", Network: "n", Pool: "10.9.0.0/24", Gateways: []string{"g"}, Revision: 1},
		{Tenant: "t", App: "v", Network: "n", Pool: "10.9.0.0/24", Users: []string{"u"}, Gateways: []string{"g"}, Revision: 2},
	}}, live)
	if err != nil || len(apps) != 1 || apps[0].OldID != "t/v" || apps[0].OldRevision != 2 {
		t.Fatalf("apps: %+v %v", apps, err)
	}
	// .3 is free: the address comes over as it is, not as the lowest free one.
	rows, err := VPNAddresses(control.VPNAddresses{
		Pools:     []control.VPNPool{{Tenant: "t", App: "v", Prefix: "10.9.0.0/24"}},
		Addresses: []control.VPNAddress{{Tenant: "t", App: "v", User: "u", Credential: "c", Address: "10.9.0.4", Revision: 3}},
	}, live)
	if err != nil || len(rows) != 1 || rows[0].OldID != "t/v/u/c" {
		t.Fatalf("addresses: %+v %v", rows, err)
	}
	var d VPNAddressData
	if json.Unmarshal(rows[0].Data, &d) != nil || d.Address != "10.9.0.4" || d.Pool != "10.9.0.0/24" {
		t.Fatalf("data: %+v", d)
	}
}
