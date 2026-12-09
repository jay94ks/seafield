// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// A slot's Recheck is 0 or 10–300 seconds, only on a balancing slot; an
// instance takes the shortest of the slots that send to it, the default
// for one with none.
func TestSlotRecheck(t *testing.T) {
	toB := func(recheck uint16) tree.SlotValue {
		return tree.SlotValue{Kind: tree.SlotBalance, Recheck: recheck, Entries: []tree.Entry{{ID: "e-b", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}}
	}
	base := treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "b.test", tree.DomainValue{}))
	for _, bad := range []uint16{9, 301} {
		if _, err := tree.Apply(base, tree.Actor{Owner: tree.Owner{Kind: tree.OwnerCluster}, Admin: true}, []tree.Op{treeOp(t, tree.OpSlotAdd, "b.test/", toB(bad))}, 1); err == nil {
			t.Fatal("recheck accepted", bad)
		}
	}
	static := tree.SlotValue{Kind: tree.SlotStatic, Recheck: 30, Static: &tree.Static{Status: 200}}
	if _, err := tree.Apply(base, tree.Actor{Owner: tree.Owner{Kind: tree.OwnerCluster}, Admin: true}, []tree.Op{treeOp(t, tree.OpSlotAdd, "b.test/s", static)}, 1); err == nil {
		t.Fatal("recheck on a static slot")
	}

	healthRecheck = tree.RecheckDefault * time.Second
	defer func() { healthRecheck = 0 }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s := Spec{Tenant: "team", App: "app-b"}
	if got := m.recheckOf(s); got != 3*time.Minute {
		t.Fatal("no tree", got)
	}
	tr := treeApply(t, base, treeOp(t, tree.OpSlotAdd, "b.test/", toB(0)), treeOp(t, tree.OpSlotAdd, "b.test/api", toB(30)))
	m.SetTree(2, tr, treeTestResolver)
	if got := m.recheckOf(s); got != 30*time.Second {
		t.Fatal("shortest slot", got)
	}
	if got := m.recheckOf(Spec{Tenant: "team", App: "other"}); got != 3*time.Minute {
		t.Fatal("another app", got)
	}
}
