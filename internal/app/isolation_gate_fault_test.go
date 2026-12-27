// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
)

// A tenant whose isolation keeps failing is kept closed in the table; the
// Bridge a deploy of another tenant brings is in the same table and opens the
// gate, pass after pass.
func TestIsolationGateDoesNotWaitForAFaultyTenant(t *testing.T) {
	owner := strings.Repeat("ab", 32) + "/" + strings.Repeat("cd", 32)
	spec := network.IsolationSpec{Schema: 1, Owner: owner}
	built := map[string]isolatedBridge{}
	// add brings a tenant's Bridge and its committed pool; base is every
	// tenant's committed pools, ahead of any one tenant's entries.
	base := 0
	add := func(tenant, device, pool string) netip.Prefix {
		prefix := netip.MustParsePrefix(pool)
		spec.Prefixes = append([]network.TenantPrefix{{Tenant: tenant, Prefix: prefix}}, spec.Prefixes...)
		base++
		spec.Bridges = append(spec.Bridges, network.IsolationBridge{Tenant: tenant, Device: device, Prefixes: []netip.Prefix{prefix}})
		built[device] = isolatedBridge{"network/bridge/" + tenant, 1}
		return prefix
	}
	add("faulty", "md0123456789ab", "10.81.0.0/28")
	theirs := add("first", "md123456789abc", "10.82.0.0/28")
	// The faulty tenant's TUN claims another tenant's pool, pass after pass.
	spec.Prefixes = append(spec.Prefixes, network.TenantPrefix{Tenant: "faulty", Prefix: theirs})
	spec.Tunnels = []network.IsolationTunnel{{Tenant: "faulty", Device: "mt0123456789ab", Prefixes: []netip.Prefix{theirs}}}

	var g isolationGate
	pass := func() []network.IsolationFault {
		t.Helper()
		contained, faults, err := network.ContainIsolation(spec, base, nil)
		if err != nil {
			t.Fatal(err)
		}
		g.open(appliedBridges(&contained, built))
		return faults
	}
	if faults := pass(); len(faults) != 1 {
		t.Fatal("the fixture has no faulty tenant", faults)
	}
	add("new", "md23456789abcd", "10.83.0.0/28")
	if faults := pass(); len(faults) != 1 {
		t.Fatal("faults", faults)
	}
	for _, key := range []string{"network/bridge/first", "network/bridge/new"} {
		if !g.covered[isolatedBridge{key, 1}] {
			t.Fatal("waits behind the faulty tenant:", key)
		}
	}
}
