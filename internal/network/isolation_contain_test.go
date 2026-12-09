// SPDX-License-Identifier: Apache-2.0

package network

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// One tenant's bad entry keeps only that tenant closed (lab B5 2026-12-07:
// one tenant's bridge route stopped jay4's whole isolation, sfc-system with
// it). Tenant a claims tenant b's pool through its TUN.
func TestContainIsolationKeepsOneTenantClosed(t *testing.T) {
	owner := strings.Repeat("ab", 32) + "/" + strings.Repeat("cd", 32)
	aPool, aRemote := netip.MustParsePrefix("10.81.0.0/28"), netip.MustParsePrefix("10.81.0.16/28")
	bPool, bRemote := netip.MustParsePrefix("10.82.0.0/28"), netip.MustParsePrefix("10.82.0.16/28")
	sysPool, sysRemote := netip.MustParsePrefix("10.254.4.0/24"), netip.MustParsePrefix("10.254.5.0/24")
	base := []TenantPrefix{{"a", aPool}, {"a", aRemote}, {"b", bPool}, {"b", bRemote}, {"sfc-system", sysPool}, {"sfc-system", sysRemote}}
	aBridge := IsolationBridge{Tenant: "a", Device: "md00000000000a", Prefixes: []netip.Prefix{aPool}, Managed: true}
	bBridge := IsolationBridge{Tenant: "b", Device: "md00000000000b", Prefixes: []netip.Prefix{bPool}, Managed: true}
	sysBridge := IsolationBridge{Tenant: "sfc-system", Device: "md000000000005", Prefixes: []netip.Prefix{sysPool}, Managed: true}
	aGood := IsolationTunnel{Tenant: "a", Device: "mt00000000000a", Prefixes: []netip.Prefix{aRemote}}
	aBad := IsolationTunnel{Tenant: "a", Device: "mt00000000000a", Prefixes: []netip.Prefix{aRemote, bRemote}}
	bTunnel := IsolationTunnel{Tenant: "b", Device: "mt00000000000b", Prefixes: []netip.Prefix{bRemote}}
	sysTunnel := IsolationTunnel{Tenant: "sfc-system", Device: "mt000000000005", Prefixes: []netip.Prefix{sysRemote}}
	spec := IsolationSpec{Schema: 1, Owner: owner,
		Prefixes: append(slices.Clone(base), TenantPrefix{"a", bRemote}),
		Bridges:  []IsolationBridge{aBridge, bBridge, sysBridge},
		Tunnels:  []IsolationTunnel{aBad, bTunnel, sysTunnel}}
	if _, err := NormalizeIsolation(spec); !errors.Is(err, ErrPolicy) || !strings.Contains(err.Error(), "overlaps") {
		t.Fatalf("whole spec: %v, want the overlap refused", err)
	}

	for _, c := range []struct {
		name     string
		previous *IsolationSpec
		aTunnel  bool
	}{
		{"never applied", nil, false},
		{"applied before", &IsolationSpec{Schema: 1, Owner: owner, Prefixes: base, Bridges: []IsolationBridge{aBridge}, Tunnels: []IsolationTunnel{aGood}}, true},
	} {
		got, faults, err := ContainIsolation(spec, len(base), c.previous)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		// the report names the tenant and why
		if len(faults) != 1 || faults[0].Tenant != "a" || !strings.Contains(faults[0].Error(), "tenant a isolation kept closed") || !strings.Contains(faults[0].Error(), "overlaps") {
			t.Fatalf("%s: faults %v", c.name, faults)
		}
		// the other tenant and sfc-system keep theirs
		for _, want := range []IsolationTunnel{bTunnel, sysTunnel} {
			if !slices.ContainsFunc(got.Tunnels, func(x IsolationTunnel) bool {
				return x.Device == want.Device && slices.Equal(x.Prefixes, want.Prefixes)
			}) {
				t.Fatalf("%s: %s TUN left out: %+v", c.name, want.Tenant, got.Tunnels)
			}
		}
		// a's Bridge keeps its drop rules: b's and sfc-system's pools stay
		// other tenants', and a's Bridge is still there
		if !slices.ContainsFunc(got.Bridges, func(b IsolationBridge) bool { return b.Device == aBridge.Device }) {
			t.Fatalf("%s: a's Bridge left out, it would accept everything", c.name)
		}
		for _, p := range got.Prefixes {
			if p.Prefix == bRemote && p.Tenant != "b" {
				t.Fatalf("%s: b's pool counted for %s", c.name, p.Tenant)
			}
		}
		rules := isolationRules(got)
		drops := 0
		for name, list := range rules.rules {
			if strings.HasPrefix(name, "out_") {
				drops += len(list)
			}
		}
		if drops == 0 {
			t.Fatalf("%s: no Bridge drop chains", c.name)
		}
		// a keeps only what was applied before, never the new allowance
		aHas := slices.ContainsFunc(got.Tunnels, func(x IsolationTunnel) bool { return x.Device == aGood.Device })
		if aHas != c.aTunnel {
			t.Fatalf("%s: a's TUN allowance kept %v, want %v", c.name, aHas, c.aTunnel)
		}
		for _, x := range got.Tunnels {
			if x.Tenant == "a" && slices.Contains(x.Prefixes, bRemote) {
				t.Fatalf("%s: a's new allowance into b's pool was applied", c.name)
			}
		}
	}

	// A committed pool overlap is no one tenant's: the whole still fails.
	broken := spec
	broken.Prefixes = append(slices.Clone(base), TenantPrefix{"b", aRemote})
	if _, _, err := ContainIsolation(broken, len(broken.Prefixes), nil); !errors.Is(err, ErrPolicy) {
		t.Fatalf("base overlap: %v, want ErrPolicy", err)
	}
}

// An across exception on a tenant's Bridge that this server cannot take
// leaves out only that exception; the tenant's Bridge and TUN stay.
func TestContainIsolationDropsOnlyTheBadException(t *testing.T) {
	owner := strings.Repeat("ab", 32) + "/" + strings.Repeat("cd", 32)
	aPool, bPool := netip.MustParsePrefix("10.81.0.0/28"), netip.MustParsePrefix("10.82.0.0/28")
	base := []TenantPrefix{{"a", aPool}, {"b", bPool}}
	aBridge := IsolationBridge{Tenant: "a", Device: "md00000000000a", Prefixes: []netip.Prefix{aPool}, Managed: true}
	bBridge := IsolationBridge{Tenant: "b", Device: "md00000000000b", Prefixes: []netip.Prefix{bPool}, Managed: true}
	spec := IsolationSpec{Schema: 1, Owner: owner, Prefixes: base, Bridges: []IsolationBridge{aBridge, bBridge},
		Across: []IsolationAcross{{Bridge: aBridge.Device, Tunnel: "mt0000000000ff", Prefixes: []netip.Prefix{bPool}, Start: true}}}
	got, faults, err := ContainIsolation(spec, len(base), nil)
	if err != nil || len(faults) != 1 || faults[0].Tenant != "a" || len(got.Across) != 0 || len(got.Bridges) != 2 {
		t.Fatalf("got %+v faults %v err %v", got, faults, err)
	}
}

// A failed tenant keeps only the last applied across exceptions of bridges
// still open, never wider than now: a bridge closing is not held by the
// tenant's fault.
func TestStillOpenAcrossOnlyNarrows(t *testing.T) {
	p := netip.MustParsePrefix
	old := []IsolationAcross{
		{Bridge: "md00000000000a", Tunnel: "mt00000000000a", Prefixes: []netip.Prefix{p("10.82.0.0/28"), p("10.82.0.16/28")}, Start: true, Accept: true},
		{Bridge: "md00000000000a", Tunnel: "mt00000000000c", Prefixes: []netip.Prefix{p("10.83.0.0/28")}, Start: true},
	}
	now := []IsolationAcross{{Bridge: "md00000000000a", Tunnel: "mt00000000000a", Prefixes: []netip.Prefix{p("10.82.0.0/28"), p("10.90.0.0/28")}, Start: true}}
	got := stillOpenAcross(old, now)
	if len(got) != 1 || got[0].Tunnel != "mt00000000000a" || !slices.Equal(got[0].Prefixes, []netip.Prefix{p("10.82.0.0/28")}) || !got[0].Start || got[0].Accept {
		t.Fatalf("kept %+v", got)
	}
	if got := stillOpenAcross(old, nil); len(got) != 0 {
		t.Fatalf("closed bridges kept %+v", got)
	}
}
