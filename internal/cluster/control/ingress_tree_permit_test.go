// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// A tenant's own tree leaves out the points of other owners, so it cannot
// tell that a host below the tenant's domain went back to the cluster. The
// view carries the judgement made with the whole tree.
func TestATenantViewCarriesThePermitJudgedWithTheWholeTree(t *testing.T) {
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	admin := tree.Actor{Admin: true, Owner: tree.Owner{Kind: tree.OwnerCluster}}
	team := tree.Actor{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "team"}}
	apply := func(tr tree.Tree, a tree.Actor, rev uint64, op tree.Op) tree.Tree {
		r, err := tree.Apply(tr, a, []tree.Op{op}, rev)
		if err != nil {
			t.Fatal(err)
		}
		return r.Tree
	}
	tr := apply(tree.Tree{}, admin, 1, tree.Op{Op: tree.OpDomainAdd, Address: "example.com", Value: raw(tree.DomainValue{Owner: team.Owner})})
	tr = apply(tr, team, 2, tree.Op{Op: tree.OpSlotAdd, Address: "shop.example.com/", Value: raw(tree.SlotValue{Kind: tree.SlotBalance,
		Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "shop", Service: "web", Port: 80}}}})})
	tr = apply(tr, admin, 3, tree.Op{Op: tree.OpDelegate, Address: "shop.example.com", Value: raw(tree.DelegateValue{Kind: tree.PointHost, Owner: tree.Owner{Kind: tree.OwnerCluster}})})
	book := IngressTreeState{Revision: 3, Roots: map[string]uint64{"team": 3, IngressClusterScope: 3}, Tree: tr}

	v := IngressTreeViewOf(book, "team")
	if len(tree.Build(v.Tree).Unpermitted()) != 0 {
		t.Fatal("the tenant's tree should not show the host that went back (the point is not in it)")
	}
	if !v.PermitChecked || len(v.Unpermitted) != 1 {
		t.Fatalf("checked %v, unpermitted %v", v.PermitChecked, v.Unpermitted)
	}
	if c := IngressTreeViewOf(book, IngressClusterScope); !c.PermitChecked || len(c.Unpermitted) != 1 {
		t.Fatalf("cluster view: %v %v", c.PermitChecked, c.Unpermitted)
	}
	other := IngressTreeViewOf(book, "other")
	if !other.PermitChecked || len(other.Unpermitted) != 0 {
		t.Fatalf("another tenant's view lists %v", other.Unpermitted)
	}
}
