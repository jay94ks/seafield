// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/netpolicy"
)

func egressCovers(list []netip.Prefix, a string) bool {
	addr := netip.MustParseAddr(a)
	return slices.ContainsFunc(list, func(p netip.Prefix) bool { return p.Contains(addr) })
}

func TestWorkspaceEgressOpensPrivateOnlyFromTheCluster(t *testing.T) {
	layers := []netpolicy.Layer{
		{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: netpolicy.LevelRecord{Allow: []string{"192.168.10.0/24"}, Deny: []string{"8.8.4.4"}}},
		{From: netpolicy.Origin{Level: netpolicy.Tenant, Tenant: "t"}, Record: netpolicy.LevelRecord{Allow: []string{"0.0.0.0/0", "api.example.com"}}},
		{From: netpolicy.Origin{Level: netpolicy.App, Tenant: "t", App: "a"}, Record: netpolicy.LevelRecord{Allow: []string{"9.9.9.9"}}},
	}
	src := workspaceEgress(netip.MustParseAddr("10.20.0.5"), netpolicy.Combine(netpolicy.Union, layers...))
	for a, want := range map[string]bool{"8.8.8.8": true, "9.9.9.9": true, "192.168.10.7": true, "192.168.11.7": false, "10.1.2.3": false, "100.64.0.1": false, "127.0.0.1": false, "10.254.0.2": false, "224.0.0.1": false} {
		if egressCovers(src.Allow, a) != want {
			t.Error("allow", a, want)
		}
	}
	// A deny wins (the table checks it first); reserved ranges are denied too.
	if !egressCovers(src.Deny, "8.8.4.4") || !egressCovers(src.Deny, "10.254.0.2") || egressCovers(src.Deny, "192.168.10.7") {
		t.Error("deny", src.Deny)
	}
	if len(src.Allow) > 128 {
		t.Error("too many prefixes", len(src.Allow))
	}
	// No list: nothing is let out.
	if s := workspaceEgress(netip.MustParseAddr("10.20.0.6"), netpolicy.Combine(netpolicy.Union)); len(s.Allow) != 0 {
		t.Error("empty lists let something out", s.Allow)
	}
}

// A cluster app with a list of its own: only its addresses and domains,
// public only, the cluster's denies kept, its failures logged as its own.
func TestClusterAppListPlanOpensOnlyItsList(t *testing.T) {
	layers := []netpolicy.Layer{
		{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: netpolicy.LevelRecord{Deny: []string{"104.16.0.9", "*.ads.example"}}},
		{From: netpolicy.Origin{Level: netpolicy.App, App: "web"}, Record: netpolicy.LevelRecord{Allow: []string{"104.16.0.1", "104.16.0.9", "api.anthropic.com"}}},
	}
	up := []netip.AddrPort{netip.MustParseAddrPort("1.1.1.1:53")}
	p := clusterAppListPlan("web", netip.MustParseAddr("10.254.1.2"), netpolicy.Combine(netpolicy.Union, layers...), up)
	for a, want := range map[string]bool{"104.16.0.1": true, "104.16.0.9": false, "8.8.8.8": false, "10.254.0.2": false} {
		if egressCovers(p.source.Allow, a) && !egressCovers(p.source.Deny, a) != want {
			t.Error("allow", a, want)
		}
	}
	if !egressCovers(p.source.Allow, "1.1.1.1") {
		t.Error("the cluster upstream is not open", p.source.Allow)
	}
	if !egressCovers(p.source.Deny, "192.168.1.1") || !egressCovers(p.source.Deny, "10.254.0.2") {
		t.Error("non-public not denied", p.source.Deny)
	}
	if len(p.domains) != 1 || p.domains[0].cluster || !slices.Equal(p.upstreams, up) || p.scope.App != "web" || p.scope.Tenant != "" || len(p.deny) != 2 {
		t.Error(p)
	}
	// The automatic list opens every public address.
	if a := clusterAppEgress(netip.MustParseAddr("10.254.1.2")); !egressCovers(a.Allow, "8.8.8.8") {
		t.Error(a)
	}
}
