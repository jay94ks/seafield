// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Watched hosts come from the tree: slot hosts in a secured group and the
// aliases of their host points; a pattern host, a plain-only group and a
// pending host are not watched.
func TestACMEWatchedHostsFromTree(t *testing.T) {
	op := func(name, at string, v any) tree.Op {
		raw, _ := json.Marshal(v)
		return tree.Op{Op: name, Address: at, Value: raw}
	}
	lb := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "shop", Name: "web", Service: "web", Port: 80}}}}
	shop := tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}
	admin := tree.Actor{Owner: tree.Owner{Kind: tree.OwnerCluster}, Admin: true}
	r, err := tree.Apply(tree.Tree{}, admin, []tree.Op{
		op(tree.OpDomainAdd, "example.com", tree.DomainValue{Owner: shop}),
		op(tree.OpSlotAdd, "shop.example.com/", lb),
		op(tree.OpAliasAdd, "shop.example.com", tree.AliasValue{Alias: "www"}),
		op(tree.OpSlotAdd, "*.example.com/", lb),
		op(tree.OpSlotAdd, "plain.example.com:80/", lb),
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	var hosts []string
	for _, h := range acmeWatchedHosts(r.Tree) {
		hosts = append(hosts, h.host)
		if h.tenant != "shop" {
			t.Fatalf("tenant of %s: %q", h.host, h.tenant)
		}
	}
	slices.Sort(hosts)
	if !slices.Equal(hosts, []string{"shop.example.com", "www.shop.example.com"}) {
		t.Fatalf("watched: %v", hosts)
	}
	if d := ingressDomains(r.Tree); !slices.Equal(d, []string{"example.com"}) {
		t.Fatalf("domains: %v", d)
	}
}

// The container list counts each slot that sends to an app or standalone
// container once, whatever its entries.
func TestSlotTargetCounts(t *testing.T) {
	app := tree.Entry{Target: tree.Target{Kind: tree.TargetApp, Tenant: "shop", Name: "web", Service: "web", Port: 80}}
	app2 := tree.Entry{Target: tree.Target{Kind: tree.TargetApp, Tenant: "shop", Name: "web", Service: "api", Port: 81}}
	one := tree.Entry{Target: tree.Target{Kind: tree.TargetStandalone, Tenant: "shop", Name: "tool", Port: 80}}
	tr := tree.Tree{Slots: map[string]tree.Slot{
		"a": {Entries: []tree.Entry{app, app2}},
		"b": {Entries: []tree.Entry{app, one}},
		"c": {Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetClusterApp, Name: "web"}}}},
	}}
	if got := slotTargetCounts(tr, "shop"); got["web"] != 2 || got["tool"] != 1 || len(got) != 2 {
		t.Fatalf("counts: %v", got)
	}
}
