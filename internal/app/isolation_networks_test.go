// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// The isolation unit is the network (lab B5 2026-12-07: a2 on n2 reached a3
// on n3, both b5a's, on jay4): a Bridge and TUN of one network agree on it,
// whatever server or kind; two networks of a tenant, or of one app, never.
func TestIsolationNetworkOfKeys(t *testing.T) {
	managed := func(kind, net, node string) string {
		return tenancy.SourceIdentity{Kind: kind, Tenant: "b5a", Network: net, Node: node}.Key()
	}
	same := [][2]string{
		{managed("bridge", "n2", "jay4"), managed("tun", "n2", "jay4")},
		{managed("bridge", "n2", "jay4"), managed("bridge", "n2", "jay3")},
		{"network/bridge/b5a/web/front/jay4", "network/tun/b5a/web/front/jay4"},
		{"network/bridge/b5a/web/front/jay4", "network/bridge/b5a/web/front/jay3"},
	}
	for _, pair := range same {
		if a, b := isolationNetworkOf("b5a", pair[0]), isolationNetworkOf("b5a", pair[1]); a != b {
			t.Fatal("one network split", pair, a, b)
		}
	}
	apart := [][2]string{
		{managed("bridge", "n2", "jay4"), managed("bridge", "n3", "jay4")},
		{"network/bridge/b5a/web/front/jay4", "network/bridge/b5a/web/back/jay4"},
		{"network/bridge/b5a/web/front/jay4", "network/bridge/b5a/api/front/jay4"},
		{managed("bridge", "front", "jay4"), "network/bridge/b5a/web/front/jay4"},
	}
	for _, pair := range apart {
		if isolationNetworkOf("b5a", pair[0]) == isolationNetworkOf("b5a", pair[1]) {
			t.Fatal("two networks counted as one", pair)
		}
	}
	system := tenancy.SourceIdentity{Kind: "bridge", Network: tenancy.SystemNetwork, Node: "jay4"}.Key()
	if got := isolationNetworkOf(tenancy.SystemScope, system); got != "managed/"+tenancy.SystemScope+"/"+tenancy.SystemNetwork {
		t.Fatal("system network identity", got)
	}
}

// A Bridge's network is what its network holds of its tenant: its own
// pools, the other members' pools; never another network's, another
// tenant's pool its TUN routes (a cross-tenant bridge route), or a server
// address.
func TestIsolationBridgeNetworks(t *testing.T) {
	p := netip.MustParsePrefix
	spec := network.IsolationSpec{
		Prefixes: []network.TenantPrefix{{Tenant: "a", Prefix: p("10.1.0.0/28")}, {Tenant: "a", Prefix: p("10.1.0.16/28")}, {Tenant: "a", Prefix: p("10.3.0.0/28")}, {Tenant: "b", Prefix: p("10.9.0.0/28")}},
		Bridges: []network.IsolationBridge{
			{Tenant: "a", Device: "md0123456789ab", Prefixes: []netip.Prefix{p("10.1.0.0/28")}},
			{Tenant: "a", Device: "md2123456789ab", Prefixes: []netip.Prefix{p("10.3.0.0/28")}},
			{Tenant: "a", Device: "md3123456789ab"},
		},
	}
	withBridgeNetworks(&spec, map[string]string{"md0123456789ab": "n2", "md2123456789ab": "n3", "md3123456789ab": "n4"}, map[string][]netip.Prefix{
		"n2": {p("10.1.0.0/28"), p("10.1.0.16/28"), p("10.9.0.0/28"), p("192.0.2.7/32")},
		"n3": {p("10.3.0.0/28")},
	})
	if got := spec.Bridges[0].Network; !slices.Equal(got, []netip.Prefix{p("10.1.0.0/28"), p("10.1.0.16/28")}) {
		t.Fatal("n2", got)
	}
	if got := spec.Bridges[1].Network; !slices.Equal(got, []netip.Prefix{p("10.3.0.0/28")}) {
		t.Fatal("n3", got)
	}
	if got := spec.Bridges[2].Network; got != nil {
		t.Fatal("a Bridge without pools got a network", got)
	}
}
