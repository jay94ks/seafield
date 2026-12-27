// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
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
		if got := ingressSlotState(v, v.Unpermitted(), s); !strings.HasPrefix(got, "no permit: ") {
			t.Fatalf("state %q", got)
		}
	}
}

// --unpermitted lists only the slots that lost their domain permit, with the
// owner and the reason, and nothing when every slot is permitted.
func TestTreeUnpermittedListsOnlyTheSlotsWithoutPermit(t *testing.T) {
	tr := permitTree(t)
	list := func(tr tree.Tree) string {
		var out, diag strings.Builder
		c := &cli.Context{Out: &out, Err: &diag}
		if err := ingressUnpermitted(c, &globals{}, "cluster", tr, tree.Build(tr).Unpermitted(), nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := list(tr); strings.Contains(got, "web.example.com") {
		t.Fatalf("a permitted slot is listed:\n%s", got)
	}
	raw, _ := json.Marshal(tree.DelegateValue{Kind: tree.PointHost, Owner: tree.Owner{Kind: tree.OwnerCluster}})
	r, err := tree.Apply(tr, tree.Actor{Admin: true, Owner: tree.Owner{Kind: tree.OwnerCluster}}, []tree.Op{{Op: tree.OpDelegate, Address: "example.com", Value: raw}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	got := list(r.Tree)
	if !strings.Contains(got, "web.example.com") || !strings.Contains(got, tree.PermitNotOwner) {
		t.Fatalf("the slot without permit is not listed with its reason:\n%s", got)
	}
}

// A server that does not judge the permit leaves it to the reader: the
// cluster view holds every point, a tenant's view does not, so only the
// cluster view is trusted for the --unpermitted list.
func TestPermitsOfAServerThatDoesNotJudge(t *testing.T) {
	tr := permitTree(t)
	raw, _ := json.Marshal(tree.DelegateValue{Kind: tree.PointHost, Owner: tree.Owner{Kind: tree.OwnerCluster}})
	r, err := tree.Apply(tr, tree.Actor{Admin: true, Owner: tree.Owner{Kind: tree.OwnerCluster}}, []tree.Op{{Op: tree.OpDelegate, Address: "example.com", Value: raw}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	view := control.IngressTreeView{Tree: r.Tree}
	if p, judged := ingressPermitsOf(view, control.IngressClusterScope); !judged || len(p) != 1 {
		t.Fatalf("cluster view: %v %v", judged, p)
	}
	if _, judged := ingressPermitsOf(view, "shop"); judged {
		t.Fatal("a tenant's view of an old server is taken as judged")
	}
	view.PermitChecked, view.Unpermitted = true, map[string]string{"x": "why"}
	if p, judged := ingressPermitsOf(view, "shop"); !judged || p["x"] != "why" {
		t.Fatalf("the server's judgement is not used: %v %v", judged, p)
	}
}
