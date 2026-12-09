// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"crypto/sha256"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/nftables"
	"github.com/google/nftables/expr"
	"github.com/jay94ks/seafield/internal/engine"
)

func ownedIsolationNamespace(t *testing.T) (string, context.Context) {
	t.Helper()
	host, authority := os.Getenv("SFC_KERNEL_HOST_NETNS"), os.Getenv("SFC_KERNEL_TEST_OWNER")
	if host == "" {
		t.Skip("owned isolated network namespace and prior rollback plan required")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || current == host || authority == "" || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host nft mutation", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	return authority, ctx
}

func isolationRuleHandles(t *testing.T, s IsolationSpec) map[string][]uint64 {
	t.Helper()
	c, table, err := lookupOwnedFirewall(isolationRules(s))
	if err != nil || table == nil {
		t.Fatal("set-layout readback", err)
	}
	out := map[string][]uint64{}
	for _, chain := range isolationRules(s).chains {
		rules, err := c.GetRules(table, chain)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rules {
			out[chain.Name] = append(out[chain.Name], r.Handle)
		}
	}
	return out
}

// A prefix change elsewhere moves only set elements: the rules (their
// handles) stay, and the readback compares the elements.
func TestRealBoundaryIsolationSetDelta(t *testing.T) {
	authority, ctx := ownedIsolationNamespace(t)
	spec := managedIsolationFixture(t)
	spec.Owner = engine.Owner(sha256.Sum256([]byte(authority+"/cluster-sets")), sha256.Sum256([]byte(authority+"/node")))
	spec, err := NormalizeIsolation(spec)
	if err != nil {
		t.Fatal(err)
	}
	grown := spec
	grown.Prefixes = append(slices.Clone(spec.Prefixes), TenantPrefix{Tenant: "third", Prefix: netip.MustParsePrefix("10.9.0.0/24")}, TenantPrefix{Tenant: "third", Prefix: netip.MustParsePrefix("fd00:9::/64")})
	if grown, err = NormalizeIsolation(grown); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, s := range []IsolationSpec{grown, spec} {
			if RemoveIsolation(context.Background(), s) == nil {
				break
			}
		}
	})
	if err := ApplyIsolation(ctx, nil, spec, true); err != nil {
		t.Fatal(err)
	}
	before := isolationRuleHandles(t, spec)
	if err := ApplyIsolation(ctx, &spec, grown, false); err != nil {
		t.Fatal("element delta", err)
	}
	after := isolationRuleHandles(t, grown)
	for name, handles := range before {
		if !slices.Equal(handles, after[name]) {
			t.Fatalf("chain %s rules were rewritten: %v → %v", name, handles, after[name])
		}
	}
	if present, err := InspectIsolation(spec); err == nil || present {
		t.Fatal("the old prefixes still read back as applied", present, err)
	}
	if err := ApplyIsolation(ctx, &grown, spec, false); err != nil {
		t.Fatal("element delta back", err)
	}
	if present, err := InspectIsolation(spec); err != nil || !present {
		t.Fatal(present, err)
	}
}

// A table sfcd wrote in the per-prefix layout (every rule marked with the
// whole spec's hash, no sets) is this owner's; the first pass replaces it by
// the set layout in one transaction, and only the set layout stays.
func TestRealBoundaryIsolationLegacyTableReplacedOnFirstPass(t *testing.T) {
	authority, ctx := ownedIsolationNamespace(t)
	spec := managedIsolationFixture(t)
	spec.Owner = engine.Owner(sha256.Sum256([]byte(authority+"/cluster-legacy")), sha256.Sum256([]byte(authority+"/node")))
	spec, err := NormalizeIsolation(spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = RemoveIsolation(context.Background(), spec) })
	c := nftConn()
	table := &nftables.Table{Name: isolationTable(spec.Owner), Family: nftables.TableFamilyINet}
	c.AddTable(table)
	accept := nftables.ChainPolicyAccept
	priority := nftables.ChainPriority(-10)
	for _, hook := range []struct {
		name string
		hook *nftables.ChainHook
	}{{"input", nftables.ChainHookInput}, {"forward", nftables.ChainHookForward}} {
		chain := c.AddChain(&nftables.Chain{Name: hook.name, Table: table, Type: nftables.ChainTypeFilter, Hooknum: hook.hook, Priority: &priority, Policy: &accept})
		c.AddRule(&nftables.Rule{Table: table, Chain: chain, Exprs: []expr.Any{&expr.Verdict{Kind: expr.VerdictReturn}}, UserData: legacyIsolationAlias(spec)})
	}
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if present, err := InspectIsolation(spec); err != nil || !present {
		t.Fatal("legacy table of the same spec is not this owner's", present, err)
	}
	other := spec
	other.Prefixes = append(slices.Clone(spec.Prefixes), TenantPrefix{Tenant: "third", Prefix: netip.MustParsePrefix("10.9.0.0/24")})
	if other, err = NormalizeIsolation(other); err != nil {
		t.Fatal(err)
	}
	if present, _ := InspectIsolation(other); present {
		t.Fatal("legacy table taken for another spec")
	}
	upgraded, err := UpgradeIsolation(ctx, spec)
	if err != nil || !upgraded {
		t.Fatal("first pass did not replace the legacy table", upgraded, err)
	}
	if _, _, ok := lookupLegacyIsolation(spec); ok {
		t.Fatal("legacy layout still there")
	}
	if _, table, err := lookupOwnedFirewall(isolationRules(spec)); err != nil || table == nil {
		t.Fatal("set layout missing after the upgrade", err)
	}
	if upgraded, err := UpgradeIsolation(ctx, spec); err != nil || upgraded {
		t.Fatal("second pass replaced again", upgraded, err)
	}
}
