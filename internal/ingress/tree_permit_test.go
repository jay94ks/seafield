// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub/logtest"
)

// A slot whose owner lost the host stops serving at the next installed tree
// (the router answers like an unknown path), says why once, and says so again
// only when it is lost again after being permitted.
func TestTreeRouterStopsAndNamesASlotWithoutPermit(t *testing.T) {
	log := logtest.Start(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	mine := tree.Owner{Kind: tree.OwnerTenant, Tenant: "team"}
	tr := treeApply(t, tree.Tree{},
		tree.Op{Op: tree.OpDomainAdd, Address: "p.test", Value: raw(tree.DomainValue{Owner: mine})})
	tm := tree.Actor{Owner: mine}
	r, err := tree.Apply(tr, tm, []tree.Op{{Op: tree.OpSlotAdd, Address: "p.test/", Value: raw(tree.SlotValue{Kind: tree.SlotBalance,
		Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "x", Service: "web", Port: 80}}}})}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	served := func(tr tree.Tree) bool { return tree.Build(tr).Match("p.test", 443, "/").Slot != "" }
	m.SetTree(2, r.Tree, treeTestResolver)
	log.Never("is not served")
	taken := treeApply(t, r.Tree, tree.Op{Op: tree.OpDelegate, Address: "p.test", Value: raw(tree.DelegateValue{Kind: tree.PointHost, Owner: tree.Owner{Kind: tree.OwnerCluster}})})
	if served(taken) {
		t.Fatal("the slot is served after the host was taken back")
	}
	m.SetTree(3, taken, treeTestResolver)
	m.SetTree(4, taken, treeTestResolver)
	log.Once("ingress slot p.test is not served: the owner of the place no longer allows this owner")
	given := treeApply(t, taken, tree.Op{Op: tree.OpDelegate, Address: "p.test", Value: raw(tree.DelegateValue{Kind: tree.PointHost, Owner: mine})})
	m.SetTree(5, given, treeTestResolver)
	m.SetTree(6, taken, treeTestResolver)
	if n := log.Count("is not served"); n != 2 {
		t.Fatalf("logged %d times, want 2 (lost, then lost again after a return)", n)
	}
}
