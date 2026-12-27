// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"testing"
)

// A down lets the original of one Task go while a stored listener observation
// still names it: the write is refused unless that observation is dropped.
func TestTrimRetiredBackendsDropsTheObservationThatNamesAGenerationLetGo(t *testing.T) {
	x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		input.Sfc.Ingress = &IngressDeclaration{Node: srvA, Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}, Routes: []IngressRouteDeclaration{{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz"}}}
	}, image("a", "b"), func(ctx *PlanningContext) { ctx.Features[FeatureTaskSurge] = true }, true)
	listener := ResourceKey("ingress", "tenant", "php-mysql", "http")
	reportListeners(t, x)
	applyReplacementWave(t, x)
	task := x.e.d.Plan.Steps[x.e.index(listener)].Identity[0]
	stage, _ := x.e.Stage(task)
	original := ObjectRef{Key: task, Generation: stage.Previous.Result.Generation, Revision: stage.Previous.Result.Revision}
	o := x.observation(listener, true, false)
	o.IngressBackends = []ObjectRef{original}
	o.Signature = ed25519.Sign(x.f.na, ObservationBytes(o))
	x.save(x.e.Observe(x.e.Revision(), o, x.now))
	x.sync()
	trimmed, err := x.a.TrimRetiredBackends()
	if err != nil {
		t.Fatal(err)
	}
	e, _ := trimmed.Execution()
	if s, _ := e.Stage(listener); s.Observation == nil {
		t.Fatal("an observation of current backends was dropped")
	}
	stale, err := x.a.clone()
	if err != nil {
		t.Fatal(err)
	}
	record := *stale.d.Active
	record.Stages[x.e.index(task)].Previous.Removed = true
	stale.d.Active = &record
	if got := stale.ValidateRefusal(); got == "" {
		t.Fatal("fixture: the stale observation is accepted")
	}
	trimmed, err = stale.TrimRetiredBackends()
	if err != nil {
		t.Fatal(err)
	}
	e, _ = trimmed.Execution()
	if s, _ := e.Stage(listener); s.Observation != nil {
		t.Fatal("the stale observation stayed")
	}
	if trimmed.Revision() != stale.Revision() {
		t.Fatal("the trim changed the revision")
	}
}
