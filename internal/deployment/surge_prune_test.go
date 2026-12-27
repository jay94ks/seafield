// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"
)

func newImage(input *Compose, name string) {
	s := input.Services[name]
	s.Image = strings.ReplaceAll(s.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
	input.Services[name] = s
}

var workerKey = ResourceKey("task", "tenant", "php-mysql", "worker")

// workerOn puts a service on node that needs web and that nothing needs.
func workerOn(input *Compose, name, node, after string) {
	s := input.Services["web"]
	s.Sfc.Node, s.Sfc.Nodes, s.Sfc.PerNode = node, nil, 0
	s.Sfc.Readiness, s.Secrets, s.Sfc.Sources, s.Environment = nil, nil, nil, nil
	s.DNS, s.DNSSearch = nil, nil
	s.Networks = map[string]Attachment{"app": s.Networks["app"]}
	s.DependsOn = Dependencies{after: {Condition: "service_started"}}
	input.Services[name] = s
}

// prunePlan checks the shape of a pruning rollout: one Close wave in front
// that stops exactly removed, then no Task of removed again, and web surges.
func prunePlan(t *testing.T, x *inventoryFixture, removed ...string) {
	t.Helper()
	p := x.e.d.Replacement.Plan
	if !p.Valid("tenant", "php-mysql") || !p.Prune || !p.Waves[0].Close {
		t.Fatalf("plan %+v", p)
	}
	var stopped []string
	for _, ref := range p.Waves[0].Targets {
		if _, err := ResourceIDFromKey("task", "tenant", "php-mysql", ref.Key); err == nil {
			stopped = append(stopped, ref.Key)
		}
	}
	slices.Sort(removed)
	if !slices.Equal(stopped, removed) {
		t.Fatalf("the first wave stops %v: %+v", stopped, p)
	}
	for _, wave := range p.Waves[1:] {
		if slices.Contains(wave.Tasks, webAKey) && !wave.Surge {
			t.Fatalf("web stops first: %+v", p)
		}
		for _, key := range removed {
			if slices.ContainsFunc(wave.Targets, func(ref ObjectRef) bool { return ref.Key == key }) {
				t.Fatalf("stopped twice: %+v", p)
			}
		}
	}
}

func allRemoved(t *testing.T, x *inventoryFixture, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if at := x.a.claim(key); at >= 0 && !x.a.d.Claims[at].Removed {
			t.Fatal("still runs", key)
		}
	}
	raw, err := x.a.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeInventory(raw); err != nil {
		t.Fatal("the finished record does not decode:", err)
	}
}

func pruneSurge(ctx *PlanningContext) {
	ctx.Features["test-prune"], ctx.Features[FeaturePruneRemoved], ctx.Features[FeaturePruneAsked], ctx.Features[FeatureTaskSurge] = true, true, true, true
}

var reportKey = ResourceKey("task", "tenant", "php-mysql", "report")

// A service that left the file and needs web does not take web's surge: it
// stops first, then web is replaced beside its original. web runs on two
// servers, so without this the stop set would span them and be refused.
func TestPruneOfADependentKeepsTheSurge(t *testing.T) {
	x := redeployedFixtureBegin(t,
		func(_ *fixture, input *Compose, _ *PlanningContext) { workerOn(input, "worker", srvA, "web") },
		func(input *Compose) { delete(input.Services, "worker"); newImage(input, "web") },
		pruneSurge, true)
	prunePlan(t, x, workerKey)
	runSplit(t, x)
	allRemoved(t, x, workerKey)
}

// Removed services that need one another all stop in the first wave.
func TestPruneOfAChainKeepsTheSurge(t *testing.T) {
	x := redeployedFixtureBegin(t,
		func(_ *fixture, input *Compose, _ *PlanningContext) {
			workerOn(input, "worker", srvA, "web")
			workerOn(input, "report", srvB, "worker")
		},
		func(input *Compose) {
			delete(input.Services, "worker")
			delete(input.Services, "report")
			newImage(input, "web")
		},
		pruneSurge, true)
	prunePlan(t, x, workerKey, reportKey)
	runSplit(t, x)
	allRemoved(t, x, workerKey, reportKey)
}

// On a server with a volume service the order is: the removed one, web beside
// its original, then the volume service.
func TestPruneOfADependentBesideAVolume(t *testing.T) {
	x := besideAVolume(t, true,
		func(input *Compose) { workerOn(input, "worker", srvA, "web") },
		func(input *Compose) { delete(input.Services, "worker") },
		func(ctx *PlanningContext) {
			ctx.Features["test-prune"], ctx.Features[FeaturePruneRemoved], ctx.Features[FeaturePruneAsked] = true, true, true
		})
	prunePlan(t, x, workerKey)
	waves := wavesOf(x, srvA)
	if len(waves) != 2 || !waves[0].Surge || waves[1].Surge || !slices.Equal(waves[1].Tasks, []string{sideKey}) {
		t.Fatalf("waves %+v", waves)
	}
	runSplit(t, x)
	allRemoved(t, x, workerKey)
}

// runWithLines is runSplit for a rollout that also stops listeners.
func runWithLines(t *testing.T, x *inventoryFixture) {
	t.Helper()
	for i := 0; i < 32 && x.e.d.Replacement.Phase != phaseComplete; i++ {
		if x.e.d.Replacement.Phase == phaseRetiring {
			if x.e.d.Replacement.surgeWave() {
				closeSurgeWave(t, x)
			} else {
				stopWave(t, x)
			}
			continue
		}
		applyReplacementWave(t, x)
		for _, step := range x.b.Steps() {
			if stage, _ := x.e.Stage(step.Key); step.Kind == "task" && stage.Result != nil {
				x.observe(step.Key, true, false)
			}
		}
		reportListeners(t, x)
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
	}
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatal(x.e.Status())
	}
}

// A removed service's own ingress line closes with it, in the first wave.
func TestPruneOfADependentWithItsOwnLine(t *testing.T) {
	own := lineA
	own.Service, own.Path = "worker", "/worker"
	x := redeployedFixtureBegin(t,
		func(f *fixture, input *Compose, ctx *PlanningContext) {
			workerOn(input, "worker", srvA, "web")
			ctx.Gateways[srvA] = ctx.Gateways[srvB]
			routeSetFixture(t, lineB, own)(f, input, ctx)
			input.Sfc.Ingress.Node = lineB.Node
		},
		func(input *Compose) {
			delete(input.Services, "worker")
			input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB}
			newImage(input, "web")
		},
		func(ctx *PlanningContext) {
			pruneSurge(ctx)
			ctx.Features[FeatureIngressRouteSet], ctx.Features[FeatureIngressLineClose] = true, true
		}, true)
	prunePlan(t, x, workerKey)
	if !slices.ContainsFunc(x.e.d.Replacement.Plan.Waves[0].Targets, func(ref ObjectRef) bool { return ref.Key == lineKey(srvA) }) {
		t.Fatalf("the line stays behind: %+v", x.e.d.Replacement.Plan)
	}
	runWithLines(t, x)
	allRemoved(t, x, workerKey, lineKey(srvA))
}

// The surge after the first wave fails and a deploy that has the service again
// takes over: the service is started anew.
func TestTakeoverBetweenThePruneAndTheSurge(t *testing.T) {
	for name, back := range map[string]bool{"the service is back": true, "still without it": false} {
		t.Run(name, func(t *testing.T) { takeoverAfterPrune(t, back) })
	}
}

func takeoverAfterPrune(t *testing.T, back bool) {
	t.Helper()
	// On the server web reaches last, so that bringing it back waits for no
	// wave behind its own.
	x := redeployedFixtureBegin(t,
		func(_ *fixture, input *Compose, _ *PlanningContext) { workerOn(input, "worker", srvB, "web") },
		func(input *Compose) { delete(input.Services, "worker"); newImage(input, "web") },
		pruneSurge, true)
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	allRemoved(t, x, workerKey)
	applyReplacementWave(t, x)
	x.observe(webAKey, false, false)
	x.sync()
	if x.a.ReplacementReady(x.now) || !x.e.d.Replacement.surgeWave() {
		t.Fatal("not stuck in web's surge", x.e.d.Replacement.Phase)
	}
	next, b, err := nextDeploy(t, x, "fix", true, func(input *Compose) {
		if back {
			workerOn(input, "worker", srvB, "web")
		} else {
			delete(input.Services, "worker")
		}
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		input.Services["web"] = web
	})
	if err != nil {
		t.Fatal(err)
	}
	x.keep(next, nil)
	x.b = b
	x.e, _ = x.a.Execution()
	applyReplacementWave(t, x)
	x.observe(webAKey, true, false)
	x.sync()
	closeAbandoned(t, x)
	runSplit(t, x)
	if at := x.a.claim(workerKey); back != (at >= 0 && !x.a.d.Claims[at].Removed) {
		t.Fatal("the service is in the file:", back)
	}
}

// A removed service that one in the file still needs cannot be planned: the
// file does not compile.
func TestPruneCannotRemoveWhatIsStillNeeded(t *testing.T) {
	f, input, ctx := replicaFixture(t)
	workerOn(&input, "worker", srvA, "web")
	workerOn(&input, "report", srvA, "worker")
	delete(input.Services, "worker")
	if _, err := CompileApp(input, f.c, ctx); err == nil {
		t.Fatal("a file that needs a missing service compiled")
	}
}

// A Task that cannot surge anyway keeps the removed service in its own wave.
func TestPruneLeavesAStopFirstWaveWhole(t *testing.T) {
	x := besideAVolume(t, true,
		func(input *Compose) { workerOn(input, "worker", srvA, "side") },
		func(input *Compose) { delete(input.Services, "worker") },
		func(ctx *PlanningContext) {
			ctx.Features["test-prune"], ctx.Features[FeaturePruneRemoved], ctx.Features[FeaturePruneAsked] = true, true, true
		})
	for _, wave := range x.e.d.Replacement.Plan.Waves {
		if wave.Close && slices.ContainsFunc(wave.Targets, func(ref ObjectRef) bool { return ref.Key == workerKey }) && x.e.d.Replacement.Plan.Waves[0].Close {
			t.Fatalf("plan %+v", x.e.d.Replacement.Plan)
		}
	}
	runSplit(t, x)
	allRemoved(t, x, workerKey)
}

// A deploy that arrives while the first wave still stops what left the file is
// refused by name; the running deploy goes on and can be taken over once that
// wave is done.
func TestTakeoverWhileThePruneStillStops(t *testing.T) {
	x := redeployedFixtureBegin(t,
		func(_ *fixture, input *Compose, _ *PlanningContext) { workerOn(input, "worker", srvB, "web") },
		func(input *Compose) { delete(input.Services, "worker"); newImage(input, "web") },
		pruneSurge, true)
	if !x.e.d.Replacement.is(phaseRetiring) {
		t.Fatal("the first wave is not stopping", x.e.d.Replacement.Phase)
	}
	fix := func(input *Compose) {
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		input.Services["web"] = web
	}
	_, _, err := nextDeploy(t, x, "fix", true, fix)
	refused(t, err, "TAKEOVER_PAST_FIRST_WAVE")
	runSplit(t, x)
	allRemoved(t, x, workerKey)
}

// A line the first wave closed and the file that takes over lists again is
// made anew.
func TestTakeoverMakesAClosedLineAgain(t *testing.T) {
	own := lineA
	own.Service, own.Path = "worker", "/worker"
	x := redeployedFixtureBegin(t,
		func(f *fixture, input *Compose, ctx *PlanningContext) {
			workerOn(input, "worker", srvB, "web")
			ctx.Gateways[srvA] = ctx.Gateways[srvB]
			routeSetFixture(t, lineB, own)(f, input, ctx)
			input.Sfc.Ingress.Node = lineB.Node
		},
		func(input *Compose) {
			delete(input.Services, "worker")
			input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB}
			newImage(input, "web")
		},
		func(ctx *PlanningContext) {
			pruneSurge(ctx)
			ctx.Features[FeatureIngressRouteSet], ctx.Features[FeatureIngressLineClose] = true, true
		}, true)
	stopWave(t, x)
	applyReplacementWave(t, x)
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	allRemoved(t, x, workerKey, lineKey(srvA))
	applyReplacementWave(t, x)
	x.observe(webAKey, false, false)
	x.sync()
	next, b, err := nextDeploy(t, x, "fix", true, func(input *Compose) {
		workerOn(input, "worker", srvB, "web")
		input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB, own}
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		input.Services["web"] = web
	})
	if err != nil {
		t.Fatal(err)
	}
	x.keep(next, nil)
	x.b = b
	x.e, _ = x.a.Execution()
	applyReplacementWave(t, x)
	x.observe(webAKey, true, false)
	x.sync()
	closeAbandoned(t, x)
	runWithLines(t, x)
	for _, key := range []string{workerKey, lineKey(srvA)} {
		if at := x.a.claim(key); at < 0 || x.a.d.Claims[at].Removed {
			t.Fatal("not made again", key)
		}
	}
}
