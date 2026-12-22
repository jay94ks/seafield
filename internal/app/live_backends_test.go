// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
)

func liveSvc(backends ...ingress.BackendSpec) []ingress.Service {
	return []ingress.Service{{ID: "web", Backends: backends}}
}

// The local binding revision keeps while the membership keeps, grows when it
// changes, and after a gateway restart starts above the kept record's.
func TestLiveBindingRevisionMonotonicAcrossRestart(t *testing.T) {
	var before liveBackends
	a := liveSvc(ingress.BackendSpec{Task: "t", Generation: 1})
	b := liveSvc(ingress.BackendSpec{Task: "t", Generation: 1}, ingress.BackendSpec{Task: "t", Generation: 2})
	r1 := before.revision("k", a, 0, nil, false)
	if again := before.revision("k", a, r1, a, true); again != r1 {
		t.Fatalf("unchanged membership moved the revision: %d -> %d", r1, again)
	}
	r2 := before.revision("k", b, r1, a, true)
	if r2 <= r1 {
		t.Fatalf("membership change did not grow it: %d -> %d", r1, r2)
	}
	// a restarted gateway: no memory, the kept record carries r2, and the
	// clock of the old boot may even be ahead of the new one
	var after liveBackends
	kept := r2 + 1<<40
	r3 := after.revision("k", b, kept, a, true)
	if r3 <= kept {
		t.Fatalf("restart went backwards: kept %d, got %d", kept, r3)
	}
	if r4 := after.revision("k", a, r3, b, true); r4 <= r3 {
		t.Fatalf("change after restart refused as a resurrection: %d -> %d", r3, r4)
	}
}

// The Raft order lists each task's generations newest first.
func TestLiveOrderPerTaskNewestFirst(t *testing.T) {
	owner := [32]byte{7}
	p := control.ResourceProjection{Goals: map[string]deployment.GoalResources{}}
	for _, task := range []string{"a", "b"} {
		g := p.Goals[task]
		g.Goal = deployment.GoalCommand{Owner: owner}
		p.Goals[task] = g
	}
	svc := ingress.Service{ID: "web", Backends: []ingress.BackendSpec{
		{Task: "a", Generation: 1, Address: netip.MustParseAddr("10.0.0.1")},
		{Task: "b", Generation: 4},
		{Task: "a", Generation: 2},
	}}
	got := liveOrder(p, svc)
	want := []ingress.Ordered{{Task: "a", Generation: 2, Owner: owner}, {Task: "a", Generation: 1, Owner: owner}, {Task: "b", Generation: 4, Owner: owner}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%d: %+v want %+v", i, got[i], want[i])
		}
	}
}

// The order carries the action Raft recorded for each generation, and the
// backend an owner reports keeps it, so the gateway can hold the report to it.
func TestLiveOrderAndOwnedBackendsCarryTheRecordedAction(t *testing.T) {
	owner := [32]byte{7}
	act := ingress.ActionRef{9}
	svc := ingress.Service{ID: "web", Backends: []ingress.BackendSpec{{Task: "a", Generation: 2, Action: &act}, {Task: "a", Generation: 1}}}
	p := control.ResourceProjection{Goals: map[string]deployment.GoalResources{
		"a": {Goal: deployment.GoalCommand{Owner: owner}},
		"g": {Goal: deployment.GoalCommand{Owner: owner}, Ingress: &ingress.Spec{DynamicBackends: true, Services: []ingress.Service{svc}}},
	}}
	got := liveOrder(p, svc)
	if len(got) != 2 || got[0].Action != act || got[1].Action != (ingress.ActionRef{}) {
		t.Fatalf("order %+v", got)
	}
	var seen *ingress.ActionRef
	for _, o := range ownedBackends(p, owner) {
		if o.Backend.Generation == 2 {
			seen = o.Backend.Action
		}
	}
	if seen == nil || *seen != act {
		t.Fatal("the owned backend lost its action")
	}
}

// A surge as the gateway sees it: the original serves alone, then both are
// reported (the successor serves, the original drains and the revision
// grows), then the original stops and leaves.
func TestLiveSurgeSequence(t *testing.T) {
	var pool ingress.LivePool
	var rev liveBackends
	owner := [32]byte{3}
	order := []ingress.Ordered{{Task: "t", Generation: 2, Owner: owner}, {Task: "t", Generation: 1, Owner: owner}}
	report := func(gen, seq uint64, gone bool) {
		pool.Accept(ingress.BackendReport{Key: "k", Service: "web", Task: "t", Generation: gen, Owner: owner, Epoch: 1, Seq: seq, Gone: gone,
			Backend: ingress.BackendSpec{ID: "t", Network: "n", Address: netip.MustParseAddr("10.0.0.1"), Port: 80, Weight: 1}})
	}
	rank := func() ([]ingress.BackendSpec, uint64) {
		pool.SetOrder("k", "web", order)
		got := pool.Rank("k", "web", order, nil)
		return got, rev.revision("k", liveSvc(got...), 0, nil, false)
	}
	report(1, 1, false)
	b1, r1 := rank()
	if len(b1) != 1 || b1[0].Draining {
		t.Fatalf("original alone: %+v", b1)
	}
	report(2, 2, false)
	b2, r2 := rank()
	if len(b2) != 2 || b2[0].Generation != 2 || b2[0].Draining || !b2[1].Draining || r2 <= r1 {
		t.Fatalf("successor serves: %+v %d %d", b2, r1, r2)
	}
	report(1, 3, true)
	b3, r3 := rank()
	if len(b3) != 1 || b3[0].Generation != 2 || b3[0].Draining || r3 <= r2 {
		t.Fatalf("original left: %+v %d %d", b3, r2, r3)
	}
}

// A restarted gateway whose reports have not come in keeps the kept record's
// revision when it keeps the kept set; the first report that changes the set
// moves the revision past the record's.
func TestLiveRestartKeepsServingUntilReports(t *testing.T) {
	var restarted liveBackends
	kept := liveSvc(ingress.BackendSpec{Task: "t", Generation: 1, Address: netip.MustParseAddr("10.0.0.1")})
	const keptRevision = 1234
	if got := restarted.revision("k", kept, keptRevision, kept, true); got != keptRevision {
		t.Fatalf("unchanged set after restart changed the revision: %d", got)
	}
	changed := liveSvc(ingress.BackendSpec{Task: "t", Generation: 2, Address: netip.MustParseAddr("10.0.0.2")})
	if got := restarted.revision("k", changed, keptRevision, kept, true); got <= keptRevision {
		t.Fatalf("a changed set must move past the record: %d", got)
	}
}

// A task generation the retirement wave stops has no successor (a whole
// replacement): its owner reports it as draining, the listener then
// acknowledges the drain (IngressDrained) and only that releases the task's
// stop. The report must carry the owner's Draining; Suspended and Revision
// stay local.
func TestLiveReportKeepsTheOwnersDraining(t *testing.T) {
	got := liveReportBackend(ingress.BackendSpec{Task: "coord", Generation: 7, Draining: true, Suspended: true, Revision: 9})
	if !got.Draining || got.Suspended || got.Revision != 0 {
		t.Fatalf("%+v", got)
	}
	var pool ingress.LivePool
	owner := [32]byte{3}
	order := []ingress.Ordered{{Task: "coord", Generation: 7, Owner: owner}}
	pool.SetOrder("k", "web", order)
	pool.Accept(ingress.BackendReport{Key: "k", Service: "web", Task: "coord", Generation: 7, Owner: owner, Epoch: 1, Seq: 1,
		Backend: liveReportBackend(ingress.BackendSpec{ID: "coord", Network: "n", Address: netip.MustParseAddr("10.0.0.1"), Port: 80, Weight: 1, Draining: true})})
	ranked := pool.Rank("k", "web", order, nil)
	if len(ranked) != 1 || !ranked[0].Draining {
		t.Fatalf("the only generation, stopped by the wave, is not draining: %+v", ranked)
	}
}

func TestAppRetiringNowIsFalseWithoutAnApp(t *testing.T) {
	if appRetiringNow(control.Apps{}, "tenant", "app") {
		t.Fatal("an unknown app is not retiring")
	}
}
