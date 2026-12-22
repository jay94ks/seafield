// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"net/netip"
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network"
)

func testBooks() Books {
	return Books{
		Apps: control.VirtualApps{Revision: 3, Apps: []control.VirtualApp{{Tenant: "t", App: "vpn", Network: "lan"}, {Tenant: "t", App: "other", Network: "nowhere"}}},
		Addresses: control.VPNAddresses{Revision: 3, Addresses: []control.VPNAddress{
			{Tenant: "t", App: "vpn", User: "u1", Credential: "c1", Address: "10.8.0.2/32", Revision: 2},
			{Tenant: "t", App: "vpn", User: "u2", Credential: "c2", Address: "10.8.0.3", Revision: 3},
			{Tenant: "t", App: "other", User: "u1", Credential: "c3", Address: "10.9.0.2", Revision: 1},
		}},
	}
}

func TestUserAddressesAreEndpointsOfTheAppsVirtualOwner(t *testing.T) {
	cluster := [32]byte{5}
	names := func(tenant, logical string) (string, bool) {
		if tenant == "t" && logical == "lan" {
			return "net-lan", true
		}
		return "", false
	}
	got := Endpoints(cluster, testBooks(), names)
	if len(got) != 2 {
		t.Fatalf("%d endpoints, want the two of the app whose network has a tunnel", len(got))
	}
	owner := network.VirtualOwner(cluster, AppID("t", "vpn"))
	for i, e := range got {
		if e.Owner != owner || e.Network != network.NetworkID(cluster, "net-lan") || e.ID == ([16]byte{}) {
			t.Fatalf("endpoint %d = %+v", i, e)
		}
	}
	if got[0].Address != netip.MustParseAddr("10.8.0.2") || got[1].Address != netip.MustParseAddr("10.8.0.3") {
		t.Fatalf("addresses %v %v", got[0].Address, got[1].Address)
	}
	if got[0].ID == got[1].ID {
		t.Fatal("two users share an endpoint id")
	}
	// the same books give the same endpoints, and they make a valid policy
	if again := Endpoints(cluster, testBooks(), names); !reflect.DeepEqual(got, again) {
		t.Fatal("not deterministic")
	}
	if _, err := network.NewPacketPolicy(got); err != nil {
		t.Fatal(err)
	}
	if none := Endpoints(cluster, testBooks(), func(string, string) (string, bool) { return "", false }); len(none) != 0 {
		t.Fatalf("an app with no tunnel here yields %d endpoints", len(none))
	}
}
