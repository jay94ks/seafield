// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
)

// Lab B5 2026-12-07 (jay4): a TUN in tenant a carried a cross-tenant open
// bridge's route to tenant b's pool. Its journal named that pool in Routes
// (#1668 layout) or HostRoutes (later), and the isolation counted it as
// tenant a's: the two tenants' prefixes overlapped and the whole isolation
// stopped with ErrPolicy, sfc-system with it. A bridge route is the other
// tenant's; only the bridge's own exception (Across) carries it.
func TestIsolationLeavesBridgeRoutesToTheOtherTenant(t *testing.T) {
	owner := strings.Repeat("ab", 32) + "/" + strings.Repeat("cd", 32)
	own, remote, other := netip.MustParsePrefix("10.81.0.0/28"), netip.MustParsePrefix("10.81.0.16/28"), netip.MustParsePrefix("10.82.0.0/28")
	pools := []network.TenantPrefix{{Tenant: "a", Prefix: own}, {Tenant: "a", Prefix: remote}, {Tenant: "b", Prefix: other}}
	layouts := map[string]network.TunnelSpec{
		"main table (#1668)": {Routes: []netip.Prefix{other, remote}, BridgeRoutes: []netip.Prefix{other}},
		"host table":         {Routes: []netip.Prefix{remote}, HostRoutes: []netip.Prefix{other}, BridgeRoutes: []netip.Prefix{other}},
	}
	for name, tunnel := range layouts {
		build := func(prefixes []network.TenantPrefix, overlay []netip.Prefix) (network.IsolationSpec, error) {
			return network.NormalizeIsolation(network.IsolationSpec{Schema: 1, Owner: owner,
				Prefixes: append(append([]network.TenantPrefix{}, pools...), prefixes...),
				Bridges:  []network.IsolationBridge{{Tenant: "a", Device: "md0123456789ab", Prefixes: []netip.Prefix{own}}},
				Tunnels:  []network.IsolationTunnel{{Tenant: "a", Device: "mt0123456789ab", Prefixes: overlay}}})
		}
		var before []network.TenantPrefix
		for _, p := range tunnel.Routes {
			before = append(before, network.TenantPrefix{Tenant: "a", Prefix: p})
		}
		if _, err := build(before, tunnel.Overlay()); !errors.Is(err, network.ErrPolicy) {
			t.Fatalf("%s: counting the bridge route as tenant a's: %v, want ErrPolicy", name, err)
		}
		spec, err := build(tunnelTenantPrefixes("a", tunnel), withoutBridgeRoutes(tunnel.Overlay(), tunnel))
		if err != nil {
			t.Fatalf("%s: isolation with a cross-tenant bridge route: %v", name, err)
		}
		if got := spec.Tunnels[0].Prefixes; len(got) != 1 || got[0] != remote {
			t.Fatalf("%s: TUN isolation prefixes %v, want only %v", name, got, remote)
		}
		for _, p := range spec.Prefixes {
			if p.Prefix == other && p.Tenant != "b" {
				t.Fatalf("%s: bridge route counted for tenant %s", name, p.Tenant)
			}
		}
	}
}
