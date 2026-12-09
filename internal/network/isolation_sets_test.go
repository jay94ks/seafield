// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/nftables"
)

func isolationRuleCount(f tunnelFirewall) int {
	n := 0
	for _, rules := range f.rules {
		n += len(rules)
	}
	return n
}

// Lab B5 2026-12-07: one rule per Bridge and other tenant's prefix outgrew a
// netlink batch on jay4. More networks elsewhere (other tenants' pools, this
// tenant's remote pools a TUN routes) only add set elements: the rules and
// their marks stay the same.
func TestIsolationRulesStayWhenNetworksGrow(t *testing.T) {
	base := managedIsolationFixture(t)
	before := isolationRules(base)
	grown := base
	grown.Prefixes = slices.Clone(base.Prefixes)
	grown.Tunnels = slices.Clone(base.Tunnels)
	grown.Tunnels[0].Prefixes = slices.Clone(base.Tunnels[0].Prefixes)
	for i := range 200 {
		tenant := fmt.Sprintf("other%03d", i%40)
		grown.Prefixes = append(grown.Prefixes, TenantPrefix{Tenant: tenant, Prefix: netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 100 + byte(i/250), byte(i % 250), 0}), 24)})
	}
	for i := range 20 {
		remote := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 3, byte(1 + i), 0}), 24)
		grown.Prefixes = append(grown.Prefixes, TenantPrefix{Tenant: "first", Prefix: remote})
		grown.Tunnels[0].Prefixes = append(grown.Tunnels[0].Prefixes, remote)
	}
	grown, err := NormalizeIsolation(grown)
	if err != nil {
		t.Fatal(err)
	}
	after := isolationRules(grown)
	if a, b := isolationRuleCount(before), isolationRuleCount(after); a != b {
		t.Fatalf("rules grew with the networks: %d → %d", a, b)
	}
	if !bytes.Equal(isolationShapeAlias(base), isolationShapeAlias(grown)) {
		t.Fatal("a prefix change changed the rules' mark: it would replace the table")
	}
	for name, rules := range before.rules {
		for i := range rules {
			if !reflect.DeepEqual(rules[i].Exprs, after.rules[name][i].Exprs) {
				t.Fatalf("rule %s/%d changed", name, i)
			}
		}
	}
	all := slices.IndexFunc(after.sets, func(s nftSet) bool { return s.set.Name == "all4" })
	if all < 0 || len(after.sets[all].elements) <= len(before.sets[all].elements) {
		t.Fatal("the new pools are not in all4")
	}
}

// Overlapping and adjacent prefixes are one interval; a prefix up to the
// last address has no end element.
func TestIntervalElementsMergeAndEnd(t *testing.T) {
	p := netip.MustParsePrefix
	got := intervalElements([]netip.Prefix{p("10.0.1.0/24"), p("10.0.0.0/24"), p("10.0.0.128/25"), p("10.0.3.0/24"), p("255.255.255.0/24")})
	var keys []string
	for _, e := range got {
		a, _ := netip.AddrFromSlice(e.Key)
		keys = append(keys, fmt.Sprintf("%s:%v", a, e.IntervalEnd))
	}
	want := "10.0.0.0:false 10.0.2.0:true 10.0.3.0:false 10.0.4.0:true 255.255.255.0:false"
	if strings.Join(keys, " ") != want {
		t.Fatalf("elements %v, want %s", keys, want)
	}
	remove, add := elementDelta(got[:2], []nftables.SetElement{got[0], {Key: []byte{10, 0, 3, 0}, IntervalEnd: true}})
	if len(remove) != 1 || !remove[0].IntervalEnd || len(add) != 1 {
		t.Fatalf("delta remove %v add %v", remove, add)
	}
}
