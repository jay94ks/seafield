// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
)

// nextDeploy compiles the running input after change against the current
// objects and addresses and begins it.
func nextDeploy(t *testing.T, x *inventoryFixture, id string, takeover bool, change func(*Compose)) (Inventory, Blueprint, error) {
	t.Helper()
	ctx := x.ctx
	ctx.Features[FeatureTakeover] = takeover
	for key, object := range x.shared.Objects("") {
		ctx.Current[key] = object
	}
	var input Compose
	raw, _ := json.Marshal(x.input)
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	change(&input)
	b, err := CompileApp(input, x.f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	next, err := x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, id, "submitter", 1, false)
	return next, b, err
}

func image(from, to string) func(*Compose) {
	return func(c *Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat(from, 64), strings.Repeat(to, 64))
		c.Services["web"] = web
	}
}

// stuckSurge is a rollout whose first wave runs a new generation that never
// becomes healthy.
func stuckSurge(t *testing.T) (*inventoryFixture, string) {
	t.Helper()
	x := surgeFixture(t)
	applyReplacementWave(t, x)
	first := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	x.observe(first, false, false)
	x.sync()
	return x, first
}

func TestTakeoverReplacesAStuckSurge(t *testing.T) {
	x, first := stuckSurge(t)
	stuck, _ := x.e.Stage(first)
	_, _, err := nextDeploy(t, x, "fix", false, image("b", "c"))
	refused(t, err, "ORIGINAL_OPERATION_PENDING")
	_, _, err = nextDeploy(t, x, "same", true, func(*Compose) {})
	refused(t, err, "TAKEOVER_SAME_INPUT")
	next, b, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	x.keep(next, nil)
	x.b = b
	x.e, _ = x.a.Execution()
	stage, _ := x.e.Stage(first)
	if stage.Abandoned == nil || stage.Abandoned.Result.Generation != stuck.Result.Generation || stage.Previous == nil || stage.Previous.Result != stuck.Previous.Result {
		t.Fatalf("abandoned %+v previous %+v", stage.Abandoned, stage.Previous)
	}
	if x.e.d.Replacement.Previous.Operation != "original" {
		t.Fatal("the serving original changed", x.e.d.Replacement.Previous.Operation)
	}
	// A third deploy waits for the abandoned containers.
	_, _, err = nextDeploy(t, x, "third", true, image("b", "d"))
	refused(t, err, "ABANDONED_STILL_CLOSING")
	applyReplacementWave(t, x)
	x.observe(first, true, false)
	x.sync()
	// Listeners go on serving the original next to the new generation.
	x.e, _ = x.a.Execution()
	if serving, ok := x.e.surgeOriginal("", first); !ok || serving.Object.Generation != stuck.Previous.Result.Generation || serving.Object.Value != stuck.Previous.Command.Value {
		t.Fatal("not the original", ok, serving.Object.Generation)
	}
	if x.a.ReplacementReady(x.now) {
		t.Fatal("originals stopped before the abandoned generation was gone")
	}
	for _, key := range x.e.AbandonedOpen() {
		at, _ := x.e.Stage(key)
		generation := at.Abandoned.Result.Generation
		owner := x.f.na
		if x.e.d.Plan.Steps[x.e.index(key)].Owner == public(x.f.nb) {
			owner = x.f.nb
		}
		signature := ed25519.Sign(owner, schema.GoneBytes(x.a.d.Cluster, key, generation, []byte(at.Abandoned.Command.Value)))
		if _, err = x.a.AbandonedGone(x.a.Revision(), key, generation+1, signature); err == nil {
			t.Fatal("another generation accepted")
		}
		x.keep(x.a.AbandonedGone(x.a.Revision(), key, generation, signature))
		revision := x.a.Revision()
		x.keep(x.a.AbandonedGone(revision, key, generation, signature))
		if x.a.Revision() != revision {
			t.Fatal("the same report changed the inventory")
		}
		x.e, _ = x.a.Execution()
	}
	if len(x.e.AbandonedOpen()) != 0 || !x.a.ReplacementReady(x.now) {
		t.Fatal("the healthy new generation did not release the original")
	}
}

func refused(t *testing.T, err error, code string) {
	t.Helper()
	var e *InputError
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

// Only abandonedClose changes the record of an abandoned generation, and a
// stored record that does not check out is refused.
func TestAbandonedRecordIsGuarded(t *testing.T) {
	x, first := stuckSurge(t)
	next, _, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := next.Execution()
	i := e.index(first)
	broken := func(change func(*StageRecord)) {
		t.Helper()
		raw, _ := json.Marshal(e.d)
		var d executionRecord
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		change(&d.Stages[i])
		if (Execution{d: d}).validate() == nil {
			t.Fatal("a broken abandoned record was accepted")
		}
		if progress(e, Execution{d: d}) {
			t.Fatal("progress changed the abandoned record")
		}
	}
	broken(func(s *StageRecord) { s.Abandoned.Step.Key = "other" })
	broken(func(s *StageRecord) { s.Abandoned.Result.Generation = s.Previous.Result.Generation })
	broken(func(s *StageRecord) { s.Abandoned.Gone = []byte("x") })
	broken(func(s *StageRecord) { s.Abandoned.Gone, s.Abandoned.Cleanup = []byte("x"), 1 })
}

// A retirement does not finish, and drop the execution, while an abandoned
// generation is open.
func TestRetirementWaitsForTheAbandonedGeneration(t *testing.T) {
	x, _ := stuckSurge(t)
	next, _, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	down, err := next.Retire(next.Revision(), x.f.c, "alice", "down", "submitter", 1, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for i := range down.d.Retirement.Targets {
		down.d.Retirement.Targets[i].Closed = true
	}
	_, err = down.FinishRetirement(down.Revision())
	refused(t, err, "ABANDONED_STILL_CLOSING")
}

// A takeover of a rollout whose originals come from a failed deploy that never
// applied one of them: the taken over rollout's base decides, so that step is
// held by its claim. The failed base is modeled on the fixture's record.
func TestTakeoverKeepsTheClaimSourceOfAFailedBase(t *testing.T) {
	x, first := stuckSurge(t)
	execution, _ := x.a.Execution()
	base := x.a.d.Active.Replacement.Previous
	at := Execution{d: *base}.index(first)
	base.CompletedAt, base.CompletionWitness = 0, nil
	base.Stages[at].Result.Code = state.ConditionFailed
	base.Stages[at].Observation = nil
	// What waited for that container was never sent.
	for i, step := range base.Plan.Steps {
		if slices.ContainsFunc(step.Dependencies, func(d Dependency) bool { return d.Key == first }) {
			stage := &base.Stages[i]
			stage.Command, stage.Result, stage.Observation, stage.Journal = nil, nil, nil, reconcile.State{}
		}
	}
	base.Stages[at].Journal.Applied = reconcile.Resource{}
	if failed := (Execution{d: *base}); !failed.settledFailure() || execution.d.Replacement.ClaimSource {
		t.Fatal("fixture", failed.Status())
	}
	x.ctx.Features[FeatureFailedBase] = true
	next, _, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	taken, _ := next.Execution()
	if !taken.d.Replacement.ClaimSource || len(taken.AbandonedOpen()) == 0 {
		t.Fatalf("the failed base is not marked %+v", taken.d.Replacement)
	}
	if got := next.ValidateRefusal(); got != "" {
		t.Fatal(got)
	}
}

// A surge whose new generation was refused fails with its originals serving;
// a deploy with other content takes it over, with nothing left behind.
func TestTakeoverOfAFailedSurge(t *testing.T) {
	x := surgeFixture(t)
	first := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	for _, step := range x.b.Steps() {
		if step.Key == first {
			break
		}
		if x.e.ReplacementAllows(step.Key) {
			x.completeStep(step.Key)
		}
	}
	x.prepare(first)
	cmd := x.send(first)
	shared, result, err := state.ApplyChecked(x.shared, x.shared.Index()+1, cmd, func(state.State, state.State, state.Command) error { return errors.New("refused") })
	if err != nil || result.Code == state.Applied {
		t.Fatal("fixture: the new generation was not refused", result, err)
	}
	x.shared = shared
	x.save(x.e.Commit(x.e.Revision(), first, cmd, result))
	x.sync()
	if x.e.Status() != "Failed" {
		t.Fatal("fixture status", x.e.Status())
	}
	_, _, err = nextDeploy(t, x, "fix", false, image("b", "c"))
	refused(t, err, "ORIGINAL_OPERATION_PENDING")
	next, _, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	taken, _ := next.Execution()
	if stage, _ := taken.Stage(first); stage.Abandoned != nil || stage.Previous == nil {
		t.Fatalf("stage %+v", stage)
	}
	if got := next.ValidateRefusal(); got != "" {
		t.Fatal(got)
	}
}

// closeAbandoned reports every abandoned generation gone by its owner.
func closeAbandoned(t *testing.T, x *inventoryFixture) {
	t.Helper()
	x.e, _ = x.a.Execution()
	for _, key := range x.e.AbandonedOpen() {
		at, _ := x.e.Stage(key)
		owner := x.f.na
		if x.e.d.Plan.Steps[x.e.index(key)].Owner == public(x.f.nb) {
			owner = x.f.nb
		}
		generation := at.Abandoned.Result.Generation
		x.keep(x.a.AbandonedGone(x.a.Revision(), key, generation, ed25519.Sign(owner, schema.GoneBytes(x.a.d.Cluster, key, generation, []byte(at.Abandoned.Command.Value)))))
		x.e, _ = x.a.Execution()
	}
}

// A deploy that took over can be taken over in turn; the originals stay what
// keeps serving.
func TestTakeoverTwice(t *testing.T) {
	x, first := stuckSurge(t)
	original, _ := x.e.Stage(first)
	take := func(id, from, to string) {
		t.Helper()
		next, b, err := nextDeploy(t, x, id, true, image(from, to))
		if err != nil {
			t.Fatal(err)
		}
		x.keep(next, nil)
		x.b, x.input = b, b.d.Input
		x.e, _ = x.a.Execution()
	}
	take("fix", "b", "c")
	applyReplacementWave(t, x)
	x.observe(first, false, false)
	x.sync()
	closeAbandoned(t, x)
	take("again", "c", "d")
	stage, _ := x.e.Stage(first)
	if stage.Abandoned == nil || stage.Previous == nil || stage.Previous.Result != original.Previous.Result || x.e.d.Replacement.Previous.Operation != "original" {
		t.Fatalf("stage %+v of %s", stage, x.e.d.Replacement.Previous.Operation)
	}
	if got := x.a.ValidateRefusal(); got != "" {
		t.Fatal(got)
	}
}

// A command without a known result may still change its node, so the deploy
// is not taken over until it has one.
func TestTakeoverWaitsForTheResultOfACommand(t *testing.T) {
	x := surgeFixture(t)
	first := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	for _, step := range x.b.Steps() {
		if step.Key == first {
			break
		}
		if x.e.ReplacementAllows(step.Key) {
			x.completeStep(step.Key)
		}
	}
	x.prepare(first)
	x.send(first)
	x.sync()
	_, _, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	refused(t, err, "TAKEOVER_COMMAND_UNKNOWN")
}

// Once the new generations serve, the originals are being stopped and the
// deploy runs to its end.
func TestTakeoverRefusedPastTheFirstWave(t *testing.T) {
	x, first := stuckSurge(t)
	x.observe(first, true, false)
	x.sync()
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	_, _, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	refused(t, err, "TAKEOVER_PAST_FIRST_WAVE")
}

// A line the stuck deploy added is carried by the deploy that takes it over.
func TestTakeoverKeepsANewIngressLine(t *testing.T) {
	setup := func(f *fixture, input *Compose, ctx *PlanningContext) {
		ctx.Gateways[srvA] = ctx.Gateways[srvB]
		routeSetFixture(t, lineB)(f, input, ctx)
		input.Sfc.Ingress.Node = lineB.Node
	}
	change := func(input *Compose) {
		image("a", "b")(input)
		input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB, lineA}
	}
	x := redeployedFixtureBegin(t, setup, change, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
		ctx.Features[FeatureIngressLineClose] = true
		ctx.Features[FeatureTaskSurge] = true
	}, true)
	applyReplacementWave(t, x)
	first := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	x.observe(first, false, false)
	x.sync()
	next, b, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(b.Steps(), func(s Step) bool { return s.Key == lineKey(srvA) }) {
		t.Fatal("the new line left the plan")
	}
	if got := next.ValidateRefusal(); got != "" {
		t.Fatal(got)
	}
}

// holdCurrentAddresses gives the planner the addresses in use, as the cluster
// does: those of the current Task objects.
func holdCurrentAddresses(x *inventoryFixture) {
	for key, object := range x.shared.Objects("") {
		var g GoalCommand
		var service ComposeService
		if json.Unmarshal([]byte(object.Value), &g) == nil && g.Kind == "task" && json.Unmarshal(g.Config, &service) == nil {
			x.ctx.Addresses[service.Networks["app"].IPv4] = ObjectRef{Key: key, Generation: object.Generation, Revision: object.Revision}
		}
	}
}

// Two listeners follow a Task whose new generation serves. One has moved to it
// and one has not: the takeover keeps the new generation as the original and
// leaves the older one, which stays until both listeners have left it.
func TestTakeoverKeepsAServingGenerationUntilEveryListenerLeftTheOlder(t *testing.T) {
	for name, inputs := range map[string]bool{"app-takeover-inputs": true, "without": false} {
		t.Run(name, func(t *testing.T) { takeoverKeepsAServingGeneration(t, inputs) })
	}
}

// takeoverKeepsAServingGeneration runs that with app-takeover-inputs on or
// off: with it the kept generation keeps its private inputs.
func takeoverKeepsAServingGeneration(t *testing.T, inputs bool) {
	t.Helper()
	servingTakeover(t, inputs, nil, nil)
}

// servingTakeover is takeoverKeepsAServingGeneration with services added by
// add. With stop set it returns the fixture and the kept Task as soon as the
// first takeover is admitted, before stop's caller sends anything of it.
func servingTakeover(t *testing.T, inputs bool, add func(*Compose), stop func(*inventoryFixture, string)) {
	t.Helper()
	x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		runtime := IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}
		if add != nil {
			add(input)
		}
		input.Sfc.Ingress = &IngressDeclaration{Node: srvA, Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: runtime, Routes: []IngressRouteDeclaration{
			{ID: "a", Host: "a.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz", Node: srvA},
			{ID: "b", Host: "b.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz", Node: srvB},
		}}
	}, image("a", "b"), func(ctx *PlanningContext) { ctx.Features[FeatureTaskSurge] = true }, true)
	listeners := []string{ResourceKey("ingress", "tenant", "php-mysql", "http"), ResourceKey("ingress", "tenant", "php-mysql", "http/"+srvB)}
	reportListeners(t, x)
	applyReplacementWave(t, x)
	stage, _ := x.e.Stage(listeners[0])
	followed := x.e.d.Plan.Steps[x.e.index(listeners[0])].Identity
	if stage.Result == nil || len(followed) == 0 {
		t.Fatal("fixture: no listener")
	}
	first := followed[0]
	original, window := x.e.SurgeWindow(first)
	if !window {
		t.Fatal("fixture: the new generation is not healthy")
	}
	served, _ := x.e.Stage(first)
	// report publishes what the listener under key serves and has drained.
	report := func(key string, backend, drained ObjectRef) {
		o := x.observation(key, true, false)
		o.IngressBackends, o.IngressDrained = []ObjectRef{backend}, []ObjectRef{drained}
		private := x.f.na
		if x.e.d.Plan.Steps[x.e.index(key)].Owner == public(x.f.nb) {
			private = x.f.nb
		}
		o.Signature = ed25519.Sign(private, ObservationBytes(o))
		x.save(x.e.Observe(x.e.Revision(), o, x.now))
		x.sync()
	}
	current := func() ObjectRef {
		s, _ := x.e.Stage(first)
		result := s.Result
		if result == nil {
			result = &s.Previous.Result
		}
		return ObjectRef{Key: first, Generation: result.Generation, Revision: result.Revision}
	}
	report(listeners[0], current(), original)
	// As the cluster does: the addresses in use are those of the current
	// objects, and the planner is told what the takeover keeps.
	x.ctx.Features[FeatureTakeoverInputs] = inputs
	x.ctx.Promoted = x.a.WithTakeoverInputs(inputs).TakeoverPromotes()
	holdCurrentAddresses(x)
	next, b, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	x.keep(next, nil)
	x.b = b
	if stop != nil {
		stop(x, first)
		return
	}
	x.e, _ = x.a.Execution()
	stage, _ = x.e.Stage(first)
	if stage.Previous == nil || stage.Previous.Result != *served.Result || stage.Abandoned == nil || stage.Abandoned.Result.Generation != original.Generation {
		t.Fatalf("previous %+v abandoned %+v", stage.Previous, stage.Abandoned)
	}
	// The kept generation reads the inputs made for it: those stay, and the
	// original's are the ones left behind.
	private, _ := x.e.Stage(ResourceKey("inputs", "tenant", "php-mysql", "web/"+srvA+"/r1"))
	if private.Previous == nil || private.Abandoned == nil || (private.Abandoned.Result.Generation < private.Previous.Result.Generation) != inputs {
		t.Fatalf("inputs %v: previous %+v abandoned %+v", inputs, private.Previous, private.Abandoned)
	}
	if x.e.ReplacementAllows(first) {
		t.Fatal("a third generation may be sent beside the two")
	}
	if got := x.a.ValidateRefusal(); got != "" {
		t.Fatal(got)
	}
	// A down before the third generation is sent does not wait for listeners,
	// and does not finish while the older generation is open.
	down, err := x.a.Retire(x.a.Revision(), x.f.c, "alice", "down", "submitter", 1, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	stopping, _ := down.Execution()
	if _, used := stopping.AbandonedInUse(first, nil); used {
		t.Fatal("a down waits for listeners")
	}
	for i := range down.d.Retirement.Targets {
		down.d.Retirement.Targets[i].Closed = true
	}
	_, err = down.FinishRetirement(down.Revision())
	refused(t, err, "ABANDONED_STILL_CLOSING")
	applyReplacementWave(t, x)
	old := original
	in := func() bool { _, used := x.e.AbandonedInUse(first, nil); return used }
	if !in() {
		t.Fatal("the older generation is free before any listener reported")
	}
	for _, key := range listeners {
		at, _ := x.e.Stage(key)
		if at.Result == nil {
			t.Fatal("a listener step has no result", key)
		}
	}
	report(listeners[0], current(), old)
	if !in() {
		t.Fatal("the older generation is free with one listener still on it")
	}
	if _, used := x.e.AbandonedInUse(first, func(owner [32]byte) bool { return owner == public(x.f.nb) }); used {
		t.Fatal("a listener on a removed server still holds the older generation")
	}
	report(listeners[1], current(), old)
	if in() {
		t.Fatal("the older generation is still held")
	}
	closeAbandoned(t, x)
	if !x.e.ReplacementAllows(first) {
		t.Fatal("the new generation is held back after the older one is gone")
	}
	// The third generation never answers, and the deploy is taken over again:
	// the promoted one is still the original, from the rollout that made it.
	applyReplacementWave(t, x)
	x.observe(first, false, false)
	x.sync()
	x.ctx.Features[FeatureTakeoverInputs] = inputs
	x.ctx.Promoted = x.a.WithTakeoverInputs(inputs).TakeoverPromotes()
	holdCurrentAddresses(x)
	again, b, err := nextDeploy(t, x, "again", true, image("c", "d"))
	if err != nil {
		t.Fatal(err)
	}
	x.keep(again, nil)
	x.b = b
	x.e, _ = x.a.Execution()
	stage, _ = x.e.Stage(first)
	if stage.Previous == nil || stage.Previous.Result != *served.Result || stage.Abandoned == nil || stage.Abandoned.Result.Generation <= stage.Previous.Result.Generation {
		t.Fatalf("previous %+v abandoned %+v", stage.Previous, stage.Abandoned)
	}
	if got := x.a.ValidateRefusal(); got != "" {
		t.Fatal(got)
	}
}
