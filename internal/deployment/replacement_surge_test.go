// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/workload"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// surgeFixture plans the rolling deploy with FeatureTaskSurge: the planner
// gives each surged Task new automatic addresses (surgeFreshAddresses).
func surgeFixture(t *testing.T) *inventoryFixture {
	t.Helper()
	return runningReplacementFixtureFor(t, nil, func(ctx *PlanningContext) {
		ctx.Features[FeatureTaskSurge] = true
	})
}

func TestSurgePlansFreshAddresses(t *testing.T) {
	x := surgeFixture(t)
	if x.e.d.Replacement == nil || x.e.d.Replacement.Phase != phaseSurging {
		t.Fatal("surge not planned")
	}
	for _, c := range x.a.Claims() {
		if c.Step.Kind != "task" || !strings.Contains(c.Step.Key, "/web/") {
			continue
		}
		var before, after ComposeService
		_ = json.Unmarshal(c.Step.Goal, &before)
		for _, step := range x.b.Steps() {
			if step.Key == c.Step.Key {
				_ = json.Unmarshal(step.Goal, &after)
			}
		}
		for alias, a := range before.Networks {
			if a.IPv4 == "" || after.Networks[alias].IPv4 == "" || a.IPv4 == after.Networks[alias].IPv4 {
				t.Fatal("surged Task kept the original's address", c.Step.Key, a.IPv4, after.Networks[alias].IPv4)
			}
		}
	}
	// Without the feature the address stays.
	plain := runningReplacementFixtureFor(t, nil, nil)
	for _, w := range plain.e.d.Replacement.Plan.Waves {
		if w.Surge {
			t.Fatal("surge planned without the feature")
		}
	}
}

func TestSurgeStartsNewBeforeStoppingOriginal(t *testing.T) {
	x := surgeFixture(t)
	r := x.e.d.Replacement
	if r == nil || len(r.Plan.Waves) != 2 || !r.Plan.Waves[0].Surge || !r.Plan.Waves[1].Surge || r.Phase != phaseSurging {
		t.Fatalf("plan %+v", r)
	}
	if _, retiring := x.a.Retirement(); retiring {
		t.Fatal("surge wave stopped the original first")
	}
	first := ResourceKey("task", "tenant", "php-mysql", "web/node-a/r1")
	second := ResourceKey("task", "tenant", "php-mysql", "web/node-b/r1")
	if !x.e.ReplacementAllows(first) || x.e.ReplacementAllows(second) {
		t.Fatal("surge wave allowed the wrong Task")
	}
	if _, ok := x.e.SurgeWindow(first); ok {
		t.Fatal("window open before the new generation ran")
	}
	applyReplacementWave(t, x)
	stage, _ := x.e.Stage(first)
	if stage.Result == nil || stage.Previous == nil || stage.Previous.Removed || stage.Result.Generation <= stage.Previous.Result.Generation {
		t.Fatal("new generation did not start next to the original")
	}
	previous, ok := x.e.SurgeWindow(first)
	if !ok || previous.Generation != stage.Previous.Result.Generation {
		t.Fatal("surge window closed while both run")
	}
	if o, ok := x.a.RunningOriginals()[first]; !ok || o.Generation != stage.Previous.Result.Generation || o.Value != stage.Previous.Command.Value {
		t.Fatal("the running original is not listed", o, ok)
	}
	if o, ok := x.e.surgeOriginal(first); !ok || !o.Present || o.Generation != previous.Generation || o.Revision != previous.Revision || o.Value != stage.Previous.Command.Value {
		t.Fatal("surge original object", o, ok)
	}
	if _, ok := x.e.surgeOriginal(second); ok {
		t.Fatal("surge original outside the wave")
	}
	if old, held := x.e.HeldExecutionAt(first, previous.Generation); !held || old.d.Operation != "original" {
		t.Fatal("original recipe lost during surge")
	}
	if _, held := x.e.HeldExecutionAt(first, stage.Result.Generation); held {
		t.Fatal("new generation resolved to the original recipe")
	}
	// An unhealthy new generation keeps the original running.
	x.observe(first, false, false)
	x.sync()
	if x.a.ReplacementReady(x.now) {
		t.Fatal("unhealthy new generation stopped the original")
	}
	x.observe(first, true, false)
	x.sync()
	if !x.a.ReplacementReady(x.now) {
		t.Fatal("healthy new generation did not release the original")
	}
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	retirement, retiring := x.a.Retirement()
	if !retiring || x.e.d.Replacement.Phase != "retiring" {
		t.Fatal("originals not stopped after the new generation served")
	}
	for _, target := range retirement.Targets {
		if target.Original.Step.Node != "node-a" {
			t.Fatal("surge stopped another server's original")
		}
	}
	if _, ok := x.e.SurgeWindow(first); !ok {
		t.Fatal("window closed before the original stopped")
	}
	if _, ok := x.a.RunningOriginals()[first]; !ok {
		t.Fatal("a stopping original left the running list before it was gone")
	}
	held := x.a.SupersededReservations()
	if len(held) != 1 || held[0].Key != workload.ParkedKey(first, previous.Generation) || held[0].Generation != previous.Generation || held[0].Node != "node-a" || held[0].Need.CPU == 0 || held[0].Need.Memory == 0 {
		t.Fatalf("running original not held against the quota: %+v", held)
	}
	closeSurgeWave(t, x)
	if held := x.a.SupersededReservations(); len(held) != 0 {
		t.Fatalf("gone original still held: %+v", held)
	}
	if o, ok := x.a.RunningOriginals()[first]; ok {
		t.Fatal("a gone original is still running", o)
	}
	stage, _ = x.e.Stage(first)
	if !stage.Previous.Removed || stage.Observation == nil || !x.a.ReplacementReady(x.now) {
		t.Fatal("closing the original lost the new generation's health")
	}
	if _, ok := x.e.SurgeWindow(first); ok {
		t.Fatal("window open after the original stopped")
	}
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	if x.e.d.Replacement.Phase != phaseSurging || x.e.d.Replacement.Wave != 1 {
		t.Fatal("second wave did not surge")
	}
	applyReplacementWave(t, x)
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	closeSurgeWave(t, x)
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatalf("status %s", x.e.Status())
	}
	for _, key := range []string{first, second} {
		s, _ := x.e.Stage(key)
		if s.Result == nil || s.Result.Code != state.Applied {
			t.Fatal("rollout lost a new generation")
		}
		claim := x.a.d.Claims[x.a.claim(key)]
		if claim.Removed || claim.Result != *s.Result {
			t.Fatal("new generation not claimed after the surge")
		}
	}
}

// closeSurgeWave stops a surge wave's originals: each is superseded and
// closes on its owner's Gone signature alone.
func closeSurgeWave(t *testing.T, x *inventoryFixture) {
	t.Helper()
	for attempt := 0; attempt < 64; attempt++ {
		retirement, ok := x.a.Retirement()
		if !ok {
			t.Fatal("no surge retirement")
		}
		pending := false
		for _, target := range retirement.Targets {
			key := target.Original.Step.Key
			if target.Closed {
				continue
			}
			pending = true
			if !target.Superseded || target.Drain != nil {
				t.Fatal("surged original stopped through its object")
			}
			if !x.a.CanRetire(key) {
				continue
			}
			value, ok := x.a.SupersededDrain(key)
			if !ok {
				t.Fatal("no superseded drain value")
			}
			owner := x.f.na
			if target.Original.Step.Owner == public(x.f.nb) {
				owner = x.f.nb
			}
			if _, err := x.a.SupersededGone(x.a.Revision(), key, ed25519.Sign(owner, schema.GoneBytes(x.f.cluster, key, target.Original.Result.Generation+1, value))); err == nil {
				t.Fatal("Gone for another generation closed the original")
			}
			x.keep(x.a.SupersededGone(x.a.Revision(), key, ed25519.Sign(owner, schema.GoneBytes(x.f.cluster, key, target.Original.Result.Generation, value))))
		}
		if !pending {
			x.keep(x.a.FinishRetirement(x.a.Revision()))
			x.e, _ = x.a.Execution()
			return
		}
	}
	t.Fatal("surge wave did not close")
}

// A Task kept alone on its node behind the app's listener is followed like
// a replica: editing it plans a surge wave on its node only, the listener
// stays out of the stop set and is kept, so the app's other routes keep
// serving (lab 2026-12-06: x8app w2/w4 with x-sfc.node, the listener went
// down with w2 and took w4's route with it for a minute).
func TestSingletonBackendSurgesWithoutStoppingTheListener(t *testing.T) {
	x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		web := input.Services["web"]
		web.Sfc.Node, web.Sfc.Nodes, web.Sfc.PerNode = "node-a", nil, 0
		input.Services["web"] = web
		input.Sfc.Ingress = &IngressDeclaration{Node: "node-a", Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}, Routes: []IngressRouteDeclaration{{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz"}}}
	}, func(input *Compose) {
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services["web"] = web
	}, func(ctx *PlanningContext) { ctx.Features[FeatureTaskSurge] = true }, true)
	listener := ResourceKey("ingress", "tenant", "php-mysql", "http")
	r := x.e.d.Replacement
	if r == nil || len(r.Plan.Waves) != 1 || !r.Plan.Waves[0].Surge {
		t.Fatalf("singleton edit did not plan one surge wave: %+v", r)
	}
	for _, ref := range r.Plan.Waves[0].Targets {
		if ref.Key == listener {
			t.Fatal("the listener is in the singleton's stop set")
		}
	}
	task := ResourceKey("task", "tenant", "php-mysql", "web")
	for _, c := range x.a.Claims() {
		if c.Step.Key == listener && !slices.Contains(c.Step.Identity, task) {
			t.Fatal("the listener does not follow the singleton", c.Step.Identity)
		}
	}
	if _, retiring := x.a.Retirement(); retiring {
		t.Fatal("the surge stopped the original first")
	}
}

// A listener keeps reporting the original of a followed Task while the Task
// waits in its surge wave for its new generation (its stage is held). The
// check reads the stage's own original; the held source view has none (lab
// 2026-12-07: every voter crashed replaying this observation).
func TestListenerReportsHeldSurgeOriginal(t *testing.T) {
	x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		web := input.Services["web"]
		web.Sfc.Node, web.Sfc.Nodes, web.Sfc.PerNode = "node-a", nil, 0
		input.Services["web"] = web
		input.Sfc.Ingress = &IngressDeclaration{Node: "node-a", Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}, Routes: []IngressRouteDeclaration{{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz"}}}
	}, func(input *Compose) {
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services["web"] = web
	}, func(ctx *PlanningContext) { ctx.Features[FeatureTaskSurge] = true }, true)
	task := ResourceKey("task", "tenant", "php-mysql", "web")
	listener := x.e.index(ResourceKey("ingress", "tenant", "php-mysql", "http"))
	at := x.e.index(task)
	if listener < 0 || at < 0 || !x.e.d.Stages[at].Held() || !x.e.surgeTask(at) {
		t.Fatal("the singleton is not held in its surge wave")
	}
	original := x.e.d.Stages[at].Previous.Result
	o := Observation{Applied: true, Healthy: true, IngressBackends: []ObjectRef{{Key: task, Generation: original.Generation, Revision: original.Revision}}}
	if !x.e.validIngressBackends(listener, o) {
		t.Fatal("the serving original of a held surge Task was refused")
	}
	o.IngressBackends[0].Revision++
	if x.e.validIngressBackends(listener, o) {
		t.Fatal("another revision of the held original was accepted")
	}
}

// reportListeners publishes each listener's serving backends as its node
// would: the current generation of each followed Task, or its original while
// the Task is held for its surge wave. Every save encodes (and validates) the
// whole Inventory as the reducer does, which is where a listener's report of
// a held original crashed every voter (lab 2026-12-07).
func reportListeners(t *testing.T, x *inventoryFixture) {
	t.Helper()
	for _, step := range x.e.Steps() {
		if step.Kind != "ingress" || len(step.Identity) == 0 {
			continue
		}
		stage, _ := x.e.Stage(step.Key)
		if stage.Result == nil {
			continue
		}
		o := x.observation(step.Key, true, false)
		o.IngressBackends = nil
		for _, key := range step.Identity {
			task, _ := x.e.Stage(key)
			if task.Held() {
				task, _ = task.HeldSource()
			}
			if task.Result != nil && task.Result.Code == state.Applied {
				o.IngressBackends = append(o.IngressBackends, ObjectRef{Key: key, Generation: task.Result.Generation, Revision: task.Result.Revision})
			}
			// In the surge window the original drains next to the new one.
			if original, ok := x.e.SurgeWindow(key); ok {
				o.IngressDrained = append(o.IngressDrained, original)
			}
		}
		private := x.f.na
		if step.Owner == public(x.f.nb) {
			private = x.f.nb
		}
		o.Signature = ed25519.Sign(private, ObservationBytes(o))
		x.save(x.e.Observe(x.e.Revision(), o, x.now))
		x.sync()
	}
}

// An app whose lines name two servers runs a listener on each, and both
// keep serving through a surge redeploy of the replicas they follow: no
// listener is replaced or retired, and every report validates.
func TestTwoServerListenersKeepServingThroughSurge(t *testing.T) {
	x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		runtime := IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}
		input.Sfc.Ingress = &IngressDeclaration{Node: "node-a", Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: runtime, Routes: []IngressRouteDeclaration{
			{ID: "a", Host: "a.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz", Node: "node-a"},
			{ID: "b", Host: "b.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz", Node: "node-b"},
		}}
	}, func(input *Compose) {
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services["web"] = web
	}, func(ctx *PlanningContext) { ctx.Features[FeatureTaskSurge] = true }, true)
	listeners := []string{ResourceKey("ingress", "tenant", "php-mysql", "http"), ResourceKey("ingress", "tenant", "php-mysql", "http/node-b")}
	r := x.e.d.Replacement
	if r == nil || len(r.Plan.Waves) == 0 {
		t.Fatalf("no replacement: %+v", r)
	}
	for _, wave := range r.Plan.Waves {
		if !wave.Surge {
			t.Fatal("a wave did not surge")
		}
		for _, ref := range wave.Targets {
			if slices.Contains(listeners, ref.Key) {
				t.Fatal("a listener is in a wave's stop set", ref.Key)
			}
		}
	}
	for wave := 0; wave < len(r.Plan.Waves); wave++ {
		reportListeners(t, x) // the wave's Tasks are held: originals serve
		applyReplacementWave(t, x)
		reportListeners(t, x) // new generations serve, the originals drain
		if !x.a.ReplacementReady(x.now) {
			t.Fatal("serving new generations did not release the wave", wave)
		}
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
		drainsOnlyOriginals(t, x)
		closeSurgeWave(t, x)
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
	}
	reportListeners(t, x)
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatalf("status %s", x.e.Status())
	}
	for _, key := range listeners {
		stage, _ := x.e.Stage(key)
		if stage.Result == nil || stage.Previous != nil || !stage.Noop {
			t.Fatal("a listener was replaced", key)
		}
		claim := x.a.d.Claims[x.a.claim(key)]
		if claim.Removed || claim.Step.Node != map[string]string{listeners[0]: "node-a", listeners[1]: "node-b"}[key] {
			t.Fatal("a listener left its server", key)
		}
	}
}

// drainsOnlyOriginals checks what the listeners drain while a surge wave
// retires: each surged Task's original, never its new generation, which
// already serves and keeps serving after the wave. A listener cannot serve a
// generation it drained again (lab 2026-12-07: x8app w4 was drained with its
// original and its listener refused it for good after the wave).
func drainsOnlyOriginals(t *testing.T, x *inventoryFixture) {
	t.Helper()
	wave, ok := x.a.Retirement()
	if !ok || !wave.KeepExecution {
		t.Fatal("the surge wave is not retiring")
	}
	for _, target := range wave.Targets {
		if target.Original.Step.Kind != "task" {
			continue
		}
		key := target.Original.Step.Key
		stage, _ := x.e.Stage(key)
		if !target.Superseded || stage.Result == nil || stage.Result.Generation == target.Original.Result.Generation {
			t.Fatal("the surged Task has no new generation next to its original", key)
		}
		if !wave.Drains(key, target.Original.Result.Generation) {
			t.Fatal("the surged original is not drained", key)
		}
		if wave.Drains(key, stage.Result.Generation) {
			t.Fatal("the new generation of a surged Task is drained", key)
		}
	}
}

// While a followed Task's new step is not applied yet, its listener keeps
// serving the generation it had. The execution would refuse that backend,
// so a listener leaves it out (IngressBackendCurrent) until the Task's
// result is there (E4 install test 2026-12-07: the refused report stopped
// the owner's pass, and the redeploy never moved).
func TestListenerLeavesOutBackendWhoseStepIsPending(t *testing.T) {
	x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		web := input.Services["web"]
		web.Sfc.Node, web.Sfc.Nodes, web.Sfc.PerNode = "node-a", nil, 0
		input.Services["web"] = web
		input.Sfc.Ingress = &IngressDeclaration{Node: "node-a", Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}, Routes: []IngressRouteDeclaration{{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz"}}}
	}, func(input *Compose) {
		// Only the line changes; web stays as it was (E4: a service was
		// added next to it).
		input.Sfc.Ingress.Routes[0].Host = "www.app.test"
	}, nil, true)
	task := ResourceKey("task", "tenant", "php-mysql", "web")
	listener := x.e.index(ResourceKey("ingress", "tenant", "php-mysql", "http"))
	at := x.e.index(task)
	if listener < 0 || at < 0 {
		t.Fatal("fixture has no listener or Task")
	}
	step := x.e.d.Plan.Steps[at]
	if stage := x.e.d.Stages[at]; stage.Result != nil || !step.BasePresent {
		t.Fatal("the Task's new step is already applied, or it had no generation")
	}
	serving := ObjectRef{Key: task, Generation: step.Base.Generation, Revision: step.Base.Revision}
	if x.e.IngressBackendCurrent(serving) {
		t.Fatal("the still serving generation of a pending step counts as current")
	}
	if x.e.validIngressBackends(listener, Observation{Applied: true, Healthy: true, IngressBackends: []ObjectRef{serving}}) {
		t.Fatal("the execution accepts what IngressBackendCurrent leaves out")
	}
	if !x.e.validIngressBackends(listener, Observation{Applied: true, Healthy: true}) {
		t.Fatal("a report without the pending backend was refused")
	}
}

// A listener acquiring its backends again mid-surge (a restart) finds the
// serving original's own committed command, not the new generation's: the
// Task object then holds only the new one (lab 2026-12-08: vps1 restarted
// mid-surge, refused x8app's original w2 and the whole listener failed).
func TestListenerFindsSurgeOriginalCommand(t *testing.T) {
	x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		web := input.Services["web"]
		web.Sfc.Node, web.Sfc.Nodes, web.Sfc.PerNode = "node-a", nil, 0
		input.Services["web"] = web
		input.Sfc.Ingress = &IngressDeclaration{Node: "node-a", Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}, Routes: []IngressRouteDeclaration{{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz"}}}
	}, func(input *Compose) {
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services["web"] = web
	}, func(ctx *PlanningContext) { ctx.Features[FeatureTaskSurge] = true }, true)
	task := ResourceKey("task", "tenant", "php-mysql", "web")
	stage, _ := x.e.Stage(task)
	if stage.Previous == nil {
		t.Fatal("no surge original")
	}
	original := stage.Previous.Result
	command, ok := x.e.IngressBackendCommand(ObjectRef{Key: task, Generation: original.Generation, Revision: original.Revision})
	if !ok || command.Value != stage.Previous.Command.Value || command.Key != task {
		t.Fatal("the serving surge original's command was not found", ok)
	}
	var goal GoalCommand
	if json.Unmarshal([]byte(command.Value), &goal) != nil || goal.Kind != "task" {
		t.Fatal("original command is not a Task goal")
	}
	if _, ok = x.e.IngressBackendCommand(ObjectRef{Key: task, Generation: original.Generation, Revision: original.Revision + 1}); ok {
		t.Fatal("another revision of the original was found")
	}
}
