// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func permitTree(t *testing.T) tree.Tree {
	t.Helper()
	mine := tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}
	d := tree.Address{Host: "example.com"}
	a := tree.Address{Host: "web.example.com", Path: "/"}
	id := tree.SlotID(a, false, "")
	return tree.Tree{
		Points: map[string]tree.Point{tree.PointID(tree.PointHost, d): {ID: tree.PointID(tree.PointHost, d), Kind: tree.PointHost, Address: d, Domain: true, Owner: mine}},
		Slots:  map[string]tree.Slot{id: {ID: id, Address: a, Owner: mine, Kind: tree.SlotBalance}},
	}
}

// Handing a domain to the cluster lists the slots that stop, before it is
// applied; handing it to the same owner lists none; the tree view marks the
// slot without a permit and says why.
func TestAssignListsTheSlotsThatStop(t *testing.T) {
	tr := permitTree(t)
	raw, _ := json.Marshal(tree.DelegateValue{Kind: tree.PointHost, Owner: tree.Owner{Kind: tree.OwnerCluster}})
	op := tree.Op{Op: tree.OpDelegate, Address: "example.com", Value: raw}
	note := stoppingSlotsNote(tr, op)
	if !strings.Contains(note, "1 slot(s)") || !strings.Contains(note, "web.example.com") {
		t.Fatalf("note %q", note)
	}
	same, _ := json.Marshal(tree.DelegateValue{Kind: tree.PointHost, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	if n := stoppingSlotsNote(tr, tree.Op{Op: tree.OpDelegate, Address: "example.com", Value: same}); n != "" {
		t.Fatalf("a no-change assign lists %q", n)
	}
	// the state shown once it is applied
	r, err := tree.Apply(tr, tree.Actor{Admin: true, Owner: tree.Owner{Kind: tree.OwnerCluster}}, []tree.Op{op}, 2)
	if err != nil {
		t.Fatal(err)
	}
	v := tree.Build(r.Tree)
	for _, s := range r.Tree.Slots {
		if got := ingressSlotState(r.Tree, v, s); !strings.HasPrefix(got, "not permitted: ") {
			t.Fatalf("state %q", got)
		}
	}
}
