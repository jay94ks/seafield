// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

func TestIngressLineCloseIsNotBaseline(t *testing.T) {
	if buildinfo.Baseline(buildinfo.AppIngressLineCloseV1) {
		t.Fatal("app-ingress-line-close is a verdict change and must not be baseline")
	}
}

var (
	lineA = IngressRouteDeclaration{Node: srvA, Host: "app.test", Path: "/admin", Service: "web", Port: 8080, HealthPath: "/readyz"}
	lineB = IngressRouteDeclaration{Node: srvB, Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
)

func lineKey(node string) string {
	return ResourceKey("ingress", "tenant", "php-mysql", IngressStepID(srvB, node))
}

func lineAction(t *testing.T, a Inventory, b Blueprint, key string) string {
	t.Helper()
	changes, err := a.Changes(b, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Key == key {
			return c.Action
		}
	}
	return ""
}

func slotPaths(t *testing.T, a Inventory) []string {
	t.Helper()
	slots, err := a.IngressAutoSlots("", true)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range slots {
		out = append(out, s.Address.Path)
	}
	slices.Sort(out)
	return out
}

// runDeploy drives the deploy wave by wave to its end.
func runDeploy(t *testing.T, x *inventoryFixture) {
	t.Helper()
	for attempt := 0; x.e.d.Replacement != nil && !x.e.d.Replacement.is(phaseComplete); attempt++ {
		if attempt > 64 {
			t.Fatal("the deploy does not end", x.e.d.Replacement.Phase)
		}
		if x.e.d.Replacement.is(phaseRetiring) {
			stopWave(t, x)
		}
		applyReplacementWave(t, x)
		observeIngresses(x)
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
	}
	observeIngresses(x)
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatal("the deploy ended", x.e.Status())
	}
}

// stopWave closes the current wave's originals. A wave that stops its own
// listener, or listeners only, has no backend drain to publish first.
func stopWave(t *testing.T, x *inventoryFixture) {
	t.Helper()
	wave := x.e.d.Replacement.Plan.Waves[x.e.d.Replacement.Wave]
	listeners := slices.ContainsFunc(wave.Targets, func(ref ObjectRef) bool {
		return x.a.d.Claims[x.a.claim(ref.Key)].Step.Kind == "ingress"
	})
	if !listeners {
		closeReplacementWave(t, x)
		return
	}
	for attempt := 0; attempt < 64; attempt++ {
		retirement, _ := x.a.Retirement()
		ready := ""
		for _, target := range retirement.Targets {
			if !target.Closed && x.a.CanRetire(target.Original.Step.Key) {
				ready = target.Original.Step.Key
				break
			}
		}
		if ready == "" {
			break
		}
		x.remove(ready)
	}
	x.keep(x.a.FinishRetirement(x.a.Revision()))
	x.e, _ = x.a.Execution()
}

// observeIngresses reports every planned listener healthy and sending to
// its backends.
func observeIngresses(x *inventoryFixture) {
	for _, step := range x.e.Steps() {
		if stage, _ := x.e.Stage(step.Key); step.Kind != "ingress" || len(step.Identity) == 0 || stage.Result == nil {
			continue
		}
		o := x.observation(step.Key, true, false)
		o.IngressBackends = nil
		for _, key := range step.Identity {
			if task, _ := x.e.Stage(key); task.Result != nil {
				o.IngressBackends = append(o.IngressBackends, ObjectRef{Key: key, Generation: task.Result.Generation, Revision: task.Result.Revision})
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

// closeLine finishes a deploy that takes down exactly the ingress keys.
func closeLine(t *testing.T, x *inventoryFixture, keys ...string) {
	t.Helper()
	var targets []string
	for _, wave := range x.e.d.Replacement.Plan.Waves {
		for _, ref := range wave.Targets {
			targets = append(targets, ref.Key)
		}
	}
	slices.Sort(targets)
	slices.Sort(keys)
	if !slices.Equal(targets, keys) {
		t.Fatal("the deploy takes down", targets)
	}
	// No second deploy takes a claim the running retirement holds.
	if _, ok := x.a.Retirement(); ok {
		if _, err := x.a.Begin(x.a.Revision(), x.f.c, x.ctx, x.b, "during", "submitter", 1, false); err == nil {
			t.Fatal("a deploy began while the retirement held the claim")
		}
	}
	runDeploy(t, x)
	for _, key := range keys {
		if !x.a.d.Claims[x.a.claim(key)].Removed {
			t.Fatal("the ingress claim stayed", key)
		}
	}
}

func lineCloseDeploy(t *testing.T, first []IngressRouteDeclaration, change func(*Compose), on bool) *inventoryFixture {
	t.Helper()
	setup := func(f *fixture, input *Compose, ctx *PlanningContext) {
		ctx.Gateways[srvA] = ctx.Gateways[srvB]
		routeSetFixture(t, first...)(f, input, ctx)
		// As a parsed file: the app's ingress node is the first line's.
		input.Sfc.Ingress.Node = first[0].Node
	}
	return redeployedFixtureBegin(t, setup, change, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
		ctx.Features[FeatureIngressLineClose] = on
		ctx.Features["test-allow-refusal"] = !on
	}, true)
}

// A node's last ingress line leaves the file while another node keeps its own:
// that node's ingress is taken down, its slot leaves the tree at once, and the
// other node's ingress is untouched.
func TestLastLineOfANodeIsClosed(t *testing.T) {
	drop := func(input *Compose) { input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB} }
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineB, lineA}, drop, true)
	before := x.a.d.Claims[x.a.claim(lineKey(srvB))]
	if paths := slotPaths(t, x.a); !slices.Equal(paths, []string{"/", "/admin"}) {
		t.Fatal("the line was dropped before its wave stops it", paths)
	}
	closeLine(t, x, lineKey(srvA))
	if paths := slotPaths(t, x.a); !slices.Equal(paths, []string{"/"}) {
		t.Fatal("the tree still asks for the removed line", paths)
	}
	after := x.a.d.Claims[x.a.claim(lineKey(srvB))]
	if after.Removed || after.Native != before.Native || after.Result.Generation != before.Result.Generation {
		t.Fatal("the other node's ingress changed")
	}
}

// Without the feature the line's ingress is kept as an orphan, as before.
func TestLastLineIsKeptWithoutTheFeature(t *testing.T) {
	drop := func(input *Compose) { input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB} }
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineB, lineA}, drop, false)
	if got := lineAction(t, x.a, x.b, lineKey(srvA)); got != "KeepOrphan" {
		t.Fatal("without the feature the diff says", got)
	}
	if _, retiring := x.a.Retirement(); retiring {
		t.Fatal("without the feature the deploy takes something down")
	}
}

// The last line of the whole app leaves the file: every ingress goes, the
// Tasks stay.
func TestLastLineOfTheAppIsClosed(t *testing.T) {
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineB, lineA}, func(input *Compose) { input.Sfc.Ingress = nil }, true)
	tasks := 0
	for _, c := range x.a.Claims() {
		if c.Step.Kind == "task" && !c.Removed {
			tasks++
		}
	}
	closeLine(t, x, lineKey(srvA), lineKey(srvB))
	if paths := slotPaths(t, x.a); len(paths) != 0 {
		t.Fatal("the tree still asks for", paths)
	}
	for _, c := range x.a.Claims() {
		if c.Step.Kind == "task" && !c.Removed {
			tasks--
		}
	}
	if tasks != 0 {
		t.Fatal("a Task was taken down with the lines")
	}
}

// An app that already holds an orphan ingress: the next deploy of the same
// file removes it.
func TestOrphanIngressGoesWithAnUnchangedRedeploy(t *testing.T) {
	drop := func(input *Compose) { input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB} }
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineB, lineA}, drop, false)
	if x.beginErr != nil {
		t.Fatal(x.beginErr)
	}
	applyReplacementWave(t, x)
	for _, step := range x.b.Steps() {
		if step.Kind == "ingress" && len(step.Identity) != 0 {
			x.observe(step.Key, true, false)
		}
	}
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatal("the orphaning deploy ended", x.e.Status())
	}
	if x.a.d.Claims[x.a.claim(lineKey(srvA))].Removed {
		t.Fatal("the orphan is gone already")
	}
	for key, object := range x.shared.Objects("") {
		x.ctx.Current[key] = object
	}
	x.ctx.Features[FeatureIngressLineClose] = true
	target, err := CompileApp(x.input, x.f.c, x.ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := x.a.WithIngressRouteSet(true).WithIngressLineClose(true)
	x.keep(a.BeginDeploy(a.Revision(), x.f.c, x.ctx, target, "again", "submitter", 1, false))
	x.b = target
	x.e, _ = x.a.Execution()
	closeLine(t, x, lineKey(srvA))
}

func ingressKey(id string) string { return ResourceKey("ingress", "tenant", "php-mysql", id) }

// The first line's server holds the key "http". Removing that line, or
// writing another server's line first, keeps every listener under its key.
func TestIngressKeysDoNotFollowTheOrderOfTheLines(t *testing.T) {
	for name, lines := range map[string][]IngressRouteDeclaration{
		"first line removed": {lineB},
		"lines reordered":    {lineB, lineA},
	} {
		t.Run(name, func(t *testing.T) {
			change := func(input *Compose) {
				input.Sfc.Ingress.Routes, input.Sfc.Ingress.Node = lines, lines[0].Node
			}
			setup := []IngressRouteDeclaration{lineA, lineB}
			x := lineCloseDeploy(t, setup, change, true)
			kept := ingressKey("http/" + srvB)
			before := x.a.d.Claims[x.a.claim(kept)]
			if before.Step.Node != srvB {
				t.Fatal(srvB+" holds", before.Step.Node)
			}
			if got := lineAction(t, x.a, x.b, kept); got == "Replace" || got == "Remove" || got == "Create" {
				t.Fatal("the diff of the kept listener says", got)
			}
			if len(lines) == 1 {
				closeLine(t, x, ingressKey("http"))
			}
			after := x.a.d.Claims[x.a.claim(kept)]
			if after.Removed || after.Native != before.Native || after.Result.Generation != before.Result.Generation {
				t.Fatal("the other server's ingress changed")
			}
		})
	}
}

// A line moved to another server gets a new key while "http" is still held.
func TestMovedIngressLineTakesNoHeldKey(t *testing.T) {
	move := func(input *Compose) {
		input.Sfc.Ingress.Routes, input.Sfc.Ingress.Node = []IngressRouteDeclaration{lineB}, srvB
	}
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineA}, move, true)
	for _, step := range x.b.Steps() {
		if step.Kind == "ingress" && (step.Key != ingressKey("http/"+srvB) || step.Node != srvB) {
			t.Fatal("the moved line is planned as", step.Key, "on", step.Node)
		}
	}
}

// redeploy begins a deploy of x.input changed by change on the running app.
func redeploy(t *testing.T, x *inventoryFixture, id string, change func(*Compose)) {
	t.Helper()
	for key, object := range x.shared.Objects("") {
		x.ctx.Current[key] = object
	}
	change(&x.input)
	target, err := CompileApp(x.input, x.f.c, x.ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := x.a.WithIngressRouteSet(true).WithIngressLineClose(true)
	x.keep(a.BeginDeploy(a.Revision(), x.f.c, x.ctx, target, id, "submitter", 1, false))
	x.b = target
	x.e, _ = x.a.Execution()
}

func setLines(lines ...IngressRouteDeclaration) func(*Compose) {
	return func(input *Compose) {
		ingress := *input.Sfc.Ingress
		ingress.Routes, ingress.Node = lines, lines[0].Node
		input.Sfc.Ingress = &ingress
	}
}

// movedLine is lineA on node-b.
func movedLine() IngressRouteDeclaration {
	moved := lineA
	moved.Node = srvB
	return moved
}

// A line moved to another server: the old listener keeps serving, with its
// slot in the tree, until the new one is healthy.
func TestMovedIngressLineClosesAfterTheNewOne(t *testing.T) {
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineA}, setLines(movedLine()), true)
	old, moved := ingressKey("http"), ingressKey("http/"+srvB)
	applyReplacementWave(t, x)
	if x.a.ClosingLine(old) || x.a.d.Claims[x.a.claim(old)].Removed || x.a.ReplacementReady(x.now) {
		t.Fatal("the old line closes before the new one is healthy")
	}
	if paths := slotPaths(t, x.a); !slices.Equal(paths, []string{"/admin"}) {
		t.Fatal("the moved path left the tree", paths)
	}
	if waiting := x.e.CloseWaiting(x.now); len(waiting) != 1 || !strings.Contains(waiting[0], moved+" on "+srvB) {
		t.Fatal("the deploy does not say what it waits for", waiting)
	}
	observeIngresses(x)
	if !x.a.ReplacementReady(x.now) {
		t.Fatal("a healthy new line does not let the old one close", x.e.CloseWaiting(x.now))
	}
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	if !x.a.ClosingLine(old) {
		t.Fatal("the closing wave does not mark the old line")
	}
	if gone, err := x.a.ClosingAddresses(); err != nil || len(gone) != 0 {
		t.Fatal("a moved path is waited for as gone", gone, err)
	}
	closeLine(t, x, old)
}

// A new line that never gets healthy: a corrected deploy is accepted, and so
// is one that puts the old line back, which never stops it.
func TestDeployTakesThePlaceOfAWaitingClose(t *testing.T) {
	for name, lines := range map[string][]IngressRouteDeclaration{
		"corrected":     {func() IngressRouteDeclaration { l := movedLine(); l.Port = 8081; return l }()},
		"old line back": {lineA},
	} {
		t.Run(name, func(t *testing.T) {
			x := lineCloseDeploy(t, []IngressRouteDeclaration{lineA}, setLines(movedLine()), true)
			old, moved := ingressKey("http"), ingressKey("http/"+srvB)
			applyReplacementWave(t, x)
			before := x.a.d.Claims[x.a.claim(old)]
			redeploy(t, x, "second", setLines(lines...))
			if x.a.ClosingLine(old) {
				t.Fatal("the old line closes at once")
			}
			runDeploy(t, x)
			after := x.a.d.Claims[x.a.claim(old)]
			if name == "old line back" {
				if after.Removed || after.Native != before.Native || !x.a.d.Claims[x.a.claim(moved)].Removed {
					t.Fatal("putting the line back stopped it")
				}
				return
			}
			if !after.Removed || x.a.d.Claims[x.a.claim(moved)].Removed {
				t.Fatal("the corrected line did not replace the old one")
			}
		})
	}
}

// taskAndClose replaces web on node-a, its listener there with it, and
// removes node-b's line, which sends to service.
func taskAndClose(t *testing.T, service string, surge bool) *inventoryFixture {
	t.Helper()
	other := lineB
	other.Service = service
	change := func(input *Compose) {
		setLines(lineA)(input)
		if !surge {
			// Replaces the listener on node-a in its Task's wave.
			input.Sfc.Ingress.Runtime.MaxConnections++
		}
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services["web"] = web
	}
	return redeployedFixtureBegin(t, func(f *fixture, input *Compose, ctx *PlanningContext) {
		web := input.Services["web"]
		web.Sfc.Node, web.Sfc.Nodes, web.Sfc.PerNode = srvA, nil, 0
		input.Services["web"] = web
		ctx.Gateways[srvA] = ctx.Gateways[srvB]
		routeSetFixture(t, lineA, other)(f, input, ctx)
		input.Sfc.Ingress.Node = srvA
	}, change, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
		ctx.Features[FeatureIngressLineClose] = true
		ctx.Features[FeatureTaskSurge] = surge
	}, true)
}

// An ingress replaced in a Task wave does not wait for the closing wave
// behind it.
func TestTaskWaveWithAClosingWave(t *testing.T) {
	x := taskAndClose(t, "db", false)
	closing := ingressKey("http/" + srvB)
	waves := x.e.d.Replacement.Plan.Waves
	if len(waves) != 2 || waves[0].Close || !waves[1].Close || len(waves[1].Targets) != 1 || waves[1].Targets[0].Key != closing {
		t.Fatalf("waves %+v", waves)
	}
	runDeploy(t, x)
	if !x.a.d.Claims[x.a.claim(closing)].Removed || x.a.d.Claims[x.a.claim(ingressKey("http"))].Removed {
		t.Fatal("the wrong ingress stayed")
	}
}

// A removed line and a new image of its service in one deploy: the listener
// that sends to the replaced Task closes first, and the Task still surges, so
// the original serves the other lines until its successor is healthy.
func TestClosingListenerDoesNotStopTheSurge(t *testing.T) {
	x := taskAndClose(t, "web", true)
	closing := ingressKey("http/" + srvB)
	waves := x.e.d.Replacement.Plan.Waves
	if len(waves) != 2 || !waves[0].Close || len(waves[0].Targets) != 1 || waves[0].Targets[0].Key != closing || !waves[1].Surge {
		t.Fatalf("waves %+v", waves)
	}
	if !x.e.d.Replacement.is(phaseRetiring) || !x.a.ClosingLine(closing) {
		t.Fatal("the leading Close wave does not stop at once", x.e.d.Replacement.Phase)
	}
	task := ResourceKey("task", "tenant", "php-mysql", "web")
	stopWave(t, x)
	applyReplacementWave(t, x)
	observeIngresses(x)
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	original := x.a.d.Claims[x.a.claim(task)]
	if !x.e.d.Replacement.is(phaseSurging) || original.Removed || !x.a.d.Claims[x.a.claim(closing)].Removed {
		t.Fatal("the original Task stopped before its successor was healthy", x.e.d.Replacement.Phase)
	}
}

// An unchanged listener that is unhealthy on its own does not keep a removed
// path open.
func TestCloseDoesNotWaitForAnUnchangedIngress(t *testing.T) {
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineB, lineA}, setLines(lineB), true)
	applyReplacementWave(t, x)
	x.observe(lineKey(srvB), false, false)
	x.sync()
	if waiting := x.e.CloseWaiting(x.now); len(waiting) != 0 || !x.a.ReplacementReady(x.now) {
		t.Fatal("the close waits for an unchanged ingress", waiting)
	}
}

// An ingress kept as an orphan before the feature still sends to a Task: a
// later deploy with a new image of that service closes it first and runs to
// its end. Without the feature the Task could not be stopped, since the
// orphan cannot drain it.
func TestNewImageBehindAnOrphanIngress(t *testing.T) {
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineB, lineA}, setLines(lineB), false)
	applyReplacementWave(t, x)
	observeIngresses(x)
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	x.ctx.Features[FeatureIngressLineClose] = true
	redeploy(t, x, "image", func(input *Compose) {
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services["web"] = web
	})
	if first := x.e.d.Replacement.Plan.Waves[0]; !first.Close || len(first.Targets) != 1 || first.Targets[0].Key != lineKey(srvA) {
		t.Fatalf("waves %+v", x.e.d.Replacement.Plan.Waves)
	}
	runDeploy(t, x)
	if !x.a.d.Claims[x.a.claim(lineKey(srvA))].Removed {
		t.Fatal("the orphan stayed")
	}
}

// A deploy that only waits to close a line is replaced, not taken over, with
// the takeover on too: nothing is left behind as abandoned.
func TestWaitingCloseIsReplacedNotTakenOver(t *testing.T) {
	x := lineCloseDeploy(t, []IngressRouteDeclaration{lineA}, setLines(movedLine()), true)
	applyReplacementWave(t, x)
	corrected := movedLine()
	corrected.Port = 8081
	x.ctx.Features[FeatureTakeover] = true
	redeploy(t, x, "second", setLines(corrected))
	for _, s := range x.e.d.Stages {
		if s.Abandoned.open() {
			t.Fatal("the waiting close was taken over", s.Key)
		}
	}
	runDeploy(t, x)
	if !x.a.d.Claims[x.a.claim(ingressKey("http"))].Removed {
		t.Fatal("the corrected line did not replace the old one")
	}
}
