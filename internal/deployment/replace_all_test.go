// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// changeAllImages is the hsim shape (a producer that consumers on other nodes
// wait for) with every service edited: the stop set spans nodes.
func changeAllImages(input Compose) {
	for name, service := range input.Services {
		service.Image = strings.ReplaceAll(service.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services[name] = service
	}
}

func TestReplaceAllLeavesTheRefusalWithoutTheRequest(t *testing.T) {
	inventory, target, _, _ := replacementEditFixture(t, nil, changeAllImages)
	plan, err := inventory.DeployReplacementPlan(target, false)
	if err != nil || plan == nil || plan.BlockedCode != "ROLLING_DEPENDENCY_CONFLICT" || plan.All || len(plan.Waves) != 0 {
		t.Fatalf("without replace-all the plan stays blocked: %+v %v", plan, err)
	}
}

func TestReplaceAllPlansOneWaveOverTheWholeClosure(t *testing.T) {
	inventory, target, _, _ := replacementEditFixture(t, nil, changeAllImages)
	target.d.ReplaceAll = true
	plan, err := inventory.DeployReplacementPlan(target, false)
	if err != nil || plan == nil || !plan.Required || !plan.All || plan.BlockedCode != "" || !plan.Valid("tenant", "php-mysql") || len(plan.Waves) != 1 {
		t.Fatalf("replace-all plan: %+v %v", plan, err)
	}
	wave := plan.Waves[0]
	if wave.Node != "" || wave.Surge || !slices.IsSorted(wave.Tasks) {
		t.Fatalf("an all wave has no node, never surges: %+v", wave)
	}
	// Every task of the app is in the one wave, on both nodes.
	nodes := map[string]bool{}
	for _, ref := range wave.Targets {
		claim := inventory.d.Claims[inventory.claim(ref.Key)]
		if claim.Step.Kind == "task" {
			nodes[claim.Step.Node] = true
		}
	}
	if len(nodes) < 2 || len(wave.Tasks) < 2 {
		t.Fatalf("the closure must span the nodes: %v %v", nodes, wave.Tasks)
	}
	// The same plan is stable.
	again, _ := inventory.DeployReplacementPlan(target, false)
	if !slices.EqualFunc(again.Waves[0].Targets, wave.Targets, func(a, b ObjectRef) bool { return a == b }) {
		t.Fatal("the plan is not deterministic")
	}
}

// Asked but not needed: a change that rolls node by node is planned as usual.
func TestReplaceAllRequestedButRollingIsKept(t *testing.T) {
	inventory, target := replacementPlanFixture(t)
	target.d.ReplaceAll = true
	plan, err := inventory.DeployReplacementPlan(target, false)
	if err != nil || plan == nil || plan.All || plan.BlockedCode != "" || len(plan.Waves) == 0 || plan.Waves[0].Node == "" {
		t.Fatalf("a rolling change is not forced into a full stop: %+v %v", plan, err)
	}
}

func TestReplaceAllPlanValidityIsExplicit(t *testing.T) {
	good := ReplacementPlan{Required: true, All: true, Waves: []ReplacementWave{{Tasks: []string{}, Targets: []ObjectRef{{Key: ResourceKey("task", "tenant", "app", "web"), Generation: 1, Revision: 1}}}}}
	if !good.Valid("tenant", "app") {
		t.Fatal("a whole replacement of one wave is valid")
	}
	for name, mutate := range map[string]func(*ReplacementPlan){
		"a node":          func(p *ReplacementPlan) { p.Waves[0].Node = srvA },
		"surge":           func(p *ReplacementPlan) { p.Waves[0].Surge = true },
		"two waves":       func(p *ReplacementPlan) { p.Waves = append(p.Waves, p.Waves[0]) },
		"no targets":      func(p *ReplacementPlan) { p.Waves[0].Targets = nil },
		"blocked and all": func(p *ReplacementPlan) { p.BlockedCode = "ORIGINAL_OPERATION_PENDING" },
	} {
		p := good
		p.Waves = slices.Clone(good.Waves)
		mutate(&p)
		if p.Valid("tenant", "app") {
			t.Fatalf("%s must not validate as a whole replacement", name)
		}
	}
	// A per-node plan validates exactly as before: a wave of no node is not one.
	perNode := ReplacementPlan{Required: true, Waves: []ReplacementWave{{Tasks: []string{}, Targets: good.Waves[0].Targets}}}
	if perNode.Valid("tenant", "app") {
		t.Fatal("a per-node wave needs its node")
	}
}

// The whole closure stops in ONE retirement across both nodes, and only after
// every old owner is closed does a new generation start, in depends_on order:
// web (node-a) waits for the NEW db (node-b) health, never the old one's.
func TestReplaceAllStopsEverythingThenStartsInDependencyOrder(t *testing.T) {
	x := redeployedFixtureBegin(t, func(*fixture, *Compose, *PlanningContext) {}, func(input *Compose) { changeAllImages(*input) }, func(ctx *PlanningContext) { ctx.Features[FeatureReplaceAll] = true }, true)
	r := x.e.d.Replacement
	if r == nil || !r.Plan.All || len(r.Plan.Waves) != 1 || !r.is(phaseRetiring) || !x.b.ReplaceAll() {
		t.Fatalf("not a whole replacement: %+v", r)
	}
	retirement, ok := x.a.Retirement()
	if !ok || !retirement.KeepExecution || len(retirement.Targets) != len(r.Plan.Waves[0].Targets) {
		t.Fatal("one retirement must hold the whole closure")
	}
	nodes := map[string]bool{}
	for _, target := range retirement.Targets {
		nodes[target.Original.Step.Node] = true
	}
	if len(nodes) < 2 {
		t.Fatalf("the retirement spans one node only: %v", nodes)
	}
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	web := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	if stage, _ := x.e.Stage(db); !stage.Held() || x.e.ReplacementAllows(db) {
		t.Fatal("a new generation may not start before every old owner is closed")
	}
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	dbStage, _ := x.e.Stage(db)
	webStage, _ := x.e.Stage(web)
	if dbStage.Result == nil || dbStage.Result.Generation <= dbStage.Previous.Result.Generation {
		t.Fatalf("the producer did not start as a new generation: %+v", dbStage.Result)
	}
	if webStage.Result == nil || webStage.Result.Generation <= webStage.Previous.Result.Generation {
		t.Fatalf("the consumer did not start as a new generation: %+v", webStage.Result)
	}
	// The producer's new generation is committed first: its object revision
	// is older than the consumer's, and its observation is the new one's
	// (the old one was cleared when the old owners closed).
	if dbStage.Result.Revision >= webStage.Result.Revision {
		t.Fatalf("start order: producer revision %d, consumer %d", dbStage.Result.Revision, webStage.Result.Revision)
	}
	if dbStage.Observation != nil && dbStage.Observation.Generation <= dbStage.Previous.Result.Generation {
		t.Fatal("the producer's health is the old generation's")
	}
	// Healthy new generations complete the one wave and the operation.
	x.observe(db, true, false)
	x.observe(web, true, false)
	x.observe(ResourceKey("task", "tenant", "php-mysql", "web/"+srvB+"/r1"), true, false)
	x.sync()
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" || x.e.ActiveOperation() != "rolling" {
		t.Fatalf("the whole replacement did not finish: %s", x.e.Status())
	}
}

func TestReplaceAllBoundsAreRefusedByName(t *testing.T) {
	if replaceAllBounds(128, 1024) != nil {
		t.Fatal("the bounds themselves are allowed")
	}
	for _, c := range [][2]int{{129, 10}, {10, 1025}} {
		var in *InputError
		if err := replaceAllBounds(c[0], c[1]); !errors.As(err, &in) || in.Code != "REPLACE_ALL_TOO_LARGE" {
			t.Fatal(c, err)
		}
	}
}

// A plan made without the request is what it was before the feature: no All
// field, and the blueprint carries no ReplaceAll mark, so an entry replayed
// from before decodes and re-encodes to the same bytes.
func TestPlansWithoutReplaceAllEncodeAsBefore(t *testing.T) {
	raw, err := json.Marshal(ReplacementPlan{Required: true, BlockedCode: "ROLLING_DEPENDENCY_CONFLICT", Blocker: "x", Waves: []ReplacementWave{{Node: "a", Tasks: []string{"t"}}}})
	if err != nil || bytes.Contains(raw, []byte(`"All"`)) {
		t.Fatal(string(raw), err)
	}
	b, err := json.Marshal(blueprintRecord{})
	if err != nil || bytes.Contains(b, []byte("ReplaceAll")) {
		t.Fatal(string(b), err)
	}
}

// The hsim-compute shape: a producer with a single-writer volume that the
// consumers on other nodes wait for (depends_on service_healthy). After a
// whole replacement closes every old owner, the consumers may not start on
// the OLD producer's health: they wait for the new generation's.
func TestReplaceAllConsumersWaitForTheNewProducerHealth(t *testing.T) {
	x := redeployedFixtureBegin(t, func(*fixture, *Compose, *PlanningContext) {}, func(input *Compose) { changeAllImages(*input) }, func(ctx *PlanningContext) { ctx.Features[FeatureReplaceAll] = true }, true)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	webs := []string{ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1"), ResourceKey("task", "tenant", "php-mysql", "web/"+srvB+"/r1")}
	retirement, _ := x.a.Retirement()
	retired := map[string]bool{}
	for _, target := range retirement.Targets {
		retired[target.Original.Step.Key] = true
	}
	for _, key := range append([]string{db}, webs...) {
		if !retired[key] {
			t.Fatalf("%s (writer volume holder or consumer) is not in the one retirement", key)
		}
	}
	closeReplacementWave(t, x)
	// The producer's new generation is allowed; no consumer is before its
	// producer has a healthy NEW generation.
	if !x.e.ReplacementAllows(db) {
		t.Fatal("the producer may start once every old owner is closed")
	}
	for _, web := range webs {
		if x.e.dependencies(x.e.index(web), x.now) {
			t.Fatal("a consumer is startable before the new producer is healthy", web)
		}
	}
	x.completeStep(db)
	x.sync()
	stage, _ := x.e.Stage(db)
	if stage.Result == nil || stage.Result.Generation <= stage.Previous.Result.Generation {
		t.Fatalf("the producer did not start a new generation: %+v", stage.Result)
	}
	// Started but not yet healthy: the consumers still wait. (Healthy new
	// generations completing the whole operation is the previous test.)
	if stage.Observation == nil || stage.Observation.Generation <= stage.Previous.Result.Generation {
		for _, web := range webs {
			if x.e.dependencies(x.e.index(web), x.now) {
				t.Fatal("a consumer is startable before the new producer is healthy", web)
			}
		}
	}
}

// A whole replacement of an app with a dynamic-backend listener (hsim-compute:
// the route follows the producer). The listener's drain acknowledgement still
// gates the stop of every task it follows, so the wave only closes once the
// listener published IngressDrained for them, and then runs to completion.
func TestReplaceAllWithAListenerWaitsForTheDrainAcknowledgement(t *testing.T) {
	setup := func(_ *fixture, input *Compose, _ *PlanningContext) {
		i := &IngressDeclaration{Node: srvA, Host: "app.test", Listeners: []ListenerDeclaration{{Address: "192.0.2.11:8080"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}}
		i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "web", 8080, "/readyz"
		input.Sfc.Ingress = i
	}
	x := redeployedFixtureBegin(t, setup, func(input *Compose) { changeAllImages(*input) }, func(ctx *PlanningContext) { ctx.Features[FeatureReplaceAll] = true }, true)
	if r := x.e.d.Replacement; r == nil || !r.Plan.All || !r.is(phaseRetiring) {
		t.Fatalf("not a whole replacement: %+v", r)
	}
	listener := ResourceKey("ingress", "tenant", "php-mysql", "http")
	retirement, _ := x.a.Retirement()
	if !retirement.Preserves(listener) {
		t.Fatal("the unchanged listener is stopped by the wave")
	}
	web := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	if x.a.CanRetire(web) {
		t.Fatal("a followed task may stop before the listener acknowledged its drain")
	}
	publishReplacementDrains(t, x)
	if !x.a.CanRetire(web) {
		t.Fatal("the listener's drain acknowledgement did not release the followed task")
	}
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	if r := x.e.d.Replacement; r == nil || !r.is(phaseApplying) && !r.is(phaseComplete) {
		t.Fatalf("the wave did not close: %+v", r)
	}
}
