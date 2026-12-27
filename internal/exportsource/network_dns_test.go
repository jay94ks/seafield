// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/network/services"
)

func TestNetworkDNSKeepsTheTenantsPolicyByNetwork(t *testing.T) {
	recs, err := NetworkDNS([]NetworkDNSFact{
		{Tenant: "shop", Network: "web", Revision: 4, Policy: services.ManagedDNSPolicy{MaxConnections: 8}},
		{Tenant: "blog", Network: "main"},
	})
	if err != nil || len(recs) != 2 {
		t.Fatalf("recs = %v, err = %v", recs, err)
	}
	if recs[0].OldID != "blog/main" || recs[1].OldID != "shop/web" || recs[1].OldRevision != 4 || recs[0].OldRevision != 1 {
		t.Fatalf("records = %+v", recs)
	}
	var d NetworkDNSData
	if json.Unmarshal(recs[1].Data, &d) != nil || d.Tenant != "shop" || d.Network != "web" || d.Policy.MaxConnections != 8 {
		t.Fatalf("data = %s", recs[1].Data)
	}
	var blank NetworkDNSData
	if json.Unmarshal(recs[0].Data, &blank) != nil || blank.Policy.Upstreams == nil {
		t.Fatalf("an unset upstream list must travel as an empty list: %s", recs[0].Data)
	}
}

func TestNetworkDNSRefusesAnInvalidName(t *testing.T) {
	if _, err := NetworkDNS([]NetworkDNSFact{{Tenant: "", Network: "web"}}); err == nil {
		t.Fatal("an invalid name was exported")
	}
}
