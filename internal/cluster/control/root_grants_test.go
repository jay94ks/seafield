// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestRootGrantDelta(t *testing.T) {
	b := RootGrantBook{Grants: []RootGrant{}}
	b, err := b.Apply(0, RootGrantDelta{Grant: []RootGrant{{Node: "jay4", Tenants: []string{"build", "shop"}}, {Node: "jay2", Tenants: []string{"build"}}}})
	if err != nil || b.Revision != 1 || len(b.Grants) != 2 || b.Grants[0].Node != "jay2" {
		t.Fatalf("grant = %+v, %v", b, err)
	}
	if !b.Allows("jay4", "build") || b.Allows("jay4", "other") || b.Allows("jay3", "build") || len(b.Tenants("jay4")) != 2 {
		t.Fatal("Allows wrong")
	}
	for name, d := range map[string]RootGrantDelta{
		"duplicate":      {Grant: []RootGrant{{Node: "jay4", Tenants: []string{"build"}}}},
		"missing revoke": {Revoke: []RootGrant{{Node: "jay3", Tenants: []string{"build"}}}},
		"empty":          {},
		"unsorted":       {Grant: []RootGrant{{Node: "jay3", Tenants: []string{"b", "a"}}}},
		"star":           {Grant: []RootGrant{{Node: "jay3", Tenants: []string{"*"}}}},
	} {
		if _, err := b.Apply(1, d); err == nil {
			t.Fatal(name, "accepted")
		}
	}
	if _, err := b.Apply(0, RootGrantDelta{Revoke: []RootGrant{{Node: "jay4", Tenants: []string{"build"}}}}); err == nil {
		t.Fatal("stale revision accepted")
	}
	b, err = b.Apply(1, RootGrantDelta{Revoke: []RootGrant{{Node: "jay4", Tenants: []string{"build", "shop"}}}})
	if err != nil || b.Revision != 2 || len(b.Grants) != 1 || b.Allows("jay4", "build") || !b.Valid() {
		t.Fatalf("revoke = %+v, %v", b, err)
	}
}

// The book through the reducer: a system administrator grants an existing
// tenant on a server, and a stale, duplicate or unknown-tenant change is
// refused.
func TestRootGrantReduce(t *testing.T) {
	f := nodeShellCore(t)
	c, err := f.p.Catalog(f.s)
	if err != nil || len(c.Tenants()) == 0 {
		t.Fatal(err)
	}
	tenant := c.Tenants()[0].ID
	f.apply("root-grant", RootGrantAction, 0, RootGrantDelta{Grant: []RootGrant{{Node: "node-a", Tenants: []string{tenant}}}}, state.Applied)
	b, err := f.p.RootGrants(f.s)
	if err != nil || b.Revision != 1 || !b.Allows("node-a", tenant) {
		t.Fatalf("book = %+v, %v", b, err)
	}
	f.apply("root-again", RootGrantAction, 1, RootGrantDelta{Grant: []RootGrant{{Node: "node-a", Tenants: []string{tenant}}}}, state.ConditionFailed)
	f.apply("root-stale", RootGrantAction, 0, RootGrantDelta{Revoke: []RootGrant{{Node: "node-a", Tenants: []string{tenant}}}}, state.ConditionFailed)
	f.apply("root-nobody", RootGrantAction, 1, RootGrantDelta{Grant: []RootGrant{{Node: "node-a", Tenants: []string{"no-such-tenant"}}}}, state.ConditionFailed)
	f.apply("root-revoke", RootGrantAction, 1, RootGrantDelta{Revoke: []RootGrant{{Node: "node-a", Tenants: []string{tenant}}}}, state.Applied)
	if b, _ = f.p.RootGrants(f.s); b.Revision != 2 || len(b.Grants) != 0 {
		t.Fatalf("after revoke = %+v", b)
	}
}
