// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// reportLeft adds to a listener report what its node adds for the Tasks that
// left the plan: it has drained each one the running retirement stops.
func reportLeft(x *inventoryFixture, listener string, o *Observation) {
	// The Inventory's view, as the reducer and the node take it.
	x.e, _ = x.a.Execution()
	o.IngressDrained = append(o.IngressDrained, x.e.LeftRoutes(listener)...)
	slices.SortFunc(o.IngressDrained, func(a, b ObjectRef) int { return strings.Compare(a.Key, b.Key) })
}

// reportHeld is the report of a listener that waits for its wave: it is still
// the committed one, and it drains what the running retirement stops.
func reportHeld(t *testing.T, x *inventoryFixture) {
	t.Helper()
	x.e, _ = x.a.Execution()
	retirement, running := x.a.Retirement()
	for _, step := range x.e.Steps() {
		stage, _ := x.e.Stage(step.Key)
		source, waiting := stage.ListenerSource()
		if !waiting {
			source, waiting = stage.HeldSource()
		}
		if !waiting && stage.Result != nil {
			source, waiting = stage, true // applied in an earlier wave
		}
		if step.Kind != "ingress" || !waiting {
			continue
		}
		claim := x.a.d.Claims[x.a.claim(step.Key)]
		o := Observation{Cluster: x.f.cluster, Plan: x.b.Digest(), Operation: x.e.d.Operation, Key: step.Key, Native: claim.Native, Owner: claim.Step.Owner, Command: state.Digest(*source.Command), Generation: source.Result.Generation, Revision: source.Result.Revision, Sequence: 1, At: x.now, Applied: true, Healthy: true, Facts: x.e.d.Facts}
		if stage.Observation != nil {
			o.Sequence = stage.Observation.Sequence + 1
		}
		if running {
			for _, target := range retirement.Targets {
				if slices.Contains(step.Identity, target.Original.Step.Key) {
					o.IngressDrained = append(o.IngressDrained, ObjectRef{Key: target.Original.Step.Key, Generation: target.Original.Result.Generation, Revision: target.Original.Result.Revision})
				}
			}
		}
		for _, key := range step.Identity {
			if original, ok := x.e.SurgeWindow(key); ok {
				o.IngressDrained = append(o.IngressDrained, original)
			}
			task, _ := x.e.Stage(key)
			if task.Held() {
				task, _ = task.HeldSource()
			}
			ref := ObjectRef{Key: key}
			if task.Result != nil {
				ref.Generation, ref.Revision = task.Result.Generation, task.Result.Revision
			}
			if task.Result != nil && x.e.IngressBackendCurrent(ref) && !slices.Contains(o.IngressDrained, ref) {
				o.IngressBackends = append(o.IngressBackends, ref)
			}
		}
		o.IngressDrained = append(o.IngressDrained, x.e.LeftRoutes(step.Key)...)
		slices.SortFunc(o.IngressDrained, func(a, b ObjectRef) int { return strings.Compare(a.Key, b.Key) })
		o.IngressDrained = slices.Compact(o.IngressDrained)
		key := x.f.na
		if claim.Step.Owner == public(x.f.nb) {
			key = x.f.nb
		}
		o.Signature = ed25519.Sign(key, ObservationBytes(o))
		x.save(x.e.Observe(x.e.Revision(), o, x.now))
		x.sync()
	}
}

func restores(t *testing.T, x *inventoryFixture) {
	t.Helper()
	raw, err := x.a.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeInventory(raw); err != nil {
		t.Fatal("the record does not decode:", err)
	}
}

// prunedFromSharedLine is a deploy that removes worker, whose line shares a
// listener with web's on every server in routes, and replaces web.
func prunedFromSharedLine(t *testing.T, routes ...IngressRouteDeclaration) *inventoryFixture {
	t.Helper()
	var workerLines []IngressRouteDeclaration
	for _, line := range routes {
		own := line
		own.Service, own.Path = "worker", "/worker"
		workerLines = append(workerLines, own)
	}
	return redeployedFixtureBegin(t,
		func(f *fixture, input *Compose, ctx *PlanningContext) {
			workerOn(input, "worker", srvA, "web")
			ctx.Gateways[srvA] = ctx.Gateways[srvB]
			routeSetFixture(t, append(slices.Clone(routes), workerLines...)...)(f, input, ctx)
			input.Sfc.Ingress.Node = srvB
		},
		func(input *Compose) {
			delete(input.Services, "worker")
			input.Sfc.Ingress.Routes = slices.Clone(routes)
			newImage(input, "web")
		},
		func(ctx *PlanningContext) {
			pruneSurge(ctx)
			ctx.Features[FeatureIngressRouteSet], ctx.Features[FeatureIngressLineClose] = true, true
		}, true)
}

func finishPruned(t *testing.T, x *inventoryFixture) {
	t.Helper()
	for i := 0; i < 32 && x.e.d.Replacement.Phase != phaseComplete; i++ {
		if x.e.d.Replacement.Phase == phaseRetiring {
			reportHeld(t, x)
			restores(t, x)
			if x.e.d.Replacement.surgeWave() {
				closeSurgeWave(t, x)
			} else {
				stopWave(t, x)
			}
			restores(t, x)
			continue
		}
		applyReplacementWave(t, x)
		for _, step := range x.b.Steps() {
			if stage, _ := x.e.Stage(step.Key); step.Kind == "task" && stage.Result != nil {
				x.observe(step.Key, true, false)
			}
		}
		reportListeners(t, x)
		reportHeld(t, x)
		restores(t, x)
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
		restores(t, x)
	}
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatal(x.e.Status())
	}
	restores(t, x)
}

// A listener that stays and also routes to a removed service reports that
// service's drain, which lets the service stop.
func TestPruneDrainsARemovedServiceFromAListenerThatStays(t *testing.T) {
	for name, routes := range map[string][]IngressRouteDeclaration{
		"one listener":  {lineB},
		"two listeners": {lineA, lineB},
	} {
		t.Run(name, func(t *testing.T) {
			x := prunedFromSharedLine(t, routes...)
			restores(t, x)
			named := 0
			for _, step := range x.e.Steps() {
				if step.Kind != "ingress" {
					continue
				}
				for _, ref := range x.e.LeftRoutes(step.Key) {
					named++
					if ref.Key != workerKey || slices.Contains(step.Identity, ref.Key) {
						t.Fatal(ref, step.Identity)
					}
				}
			}
			if named == 0 {
				t.Fatal("no listener is asked about the removed service", x.e.d.Replacement.Plan)
			}
			finishPruned(t, x)
			allRemoved(t, x, workerKey)
			for _, step := range x.e.Steps() {
				if len(x.e.LeftRoutes(step.Key)) != 0 {
					t.Fatal("still named after the retirement")
				}
			}
		})
	}
}

// The service stops only once every listener has named its drain, and a
// removed Task is named in IngressDrained only, with the generation the
// retirement stops.
func TestPruneHoldsARemovedServiceUntilItsListenerDrainsIt(t *testing.T) {
	x := prunedFromSharedLine(t, lineA, lineB)
	var listeners []Step
	for _, step := range x.e.Steps() {
		if step.Kind == "ingress" && len(x.e.LeftRoutes(step.Key)) != 0 {
			listeners = append(listeners, step)
		}
	}
	if len(listeners) != 2 {
		t.Fatal(listeners)
	}
	if x.a.CanRetire(workerKey) {
		t.Fatal("stopped before any report")
	}
	step := listeners[0]
	ref := x.e.LeftRoutes(step.Key)[0]
	stage, _ := x.e.Stage(step.Key)
	source, waiting := stage.HeldSource()
	if !waiting {
		t.Fatal("the listener does not wait")
	}
	claim := x.a.d.Claims[x.a.claim(step.Key)]
	var last Observation
	report := func(o Observation) string {
		o.Cluster, o.Plan, o.Operation, o.Key = x.f.cluster, x.b.Digest(), x.e.d.Operation, step.Key
		o.Native, o.Owner, o.Command = claim.Native, claim.Step.Owner, state.Digest(*source.Command)
		o.Generation, o.Revision = source.Result.Generation, source.Result.Revision
		o.Sequence, o.At, o.Applied, o.Healthy, o.Facts = 1, x.now, true, true, x.e.d.Facts
		key := x.f.na
		if claim.Step.Owner == public(x.f.nb) {
			key = x.f.nb
		}
		o.Signature = ed25519.Sign(key, ObservationBytes(o))
		last = o
		return x.e.ObserveRefusal(x.e.Revision(), o, x.now)
	}
	if why := report(Observation{IngressDrained: []ObjectRef{ref}}); why != "" {
		t.Fatal(why)
	}
	older := ref
	older.Generation--
	if report(Observation{IngressDrained: []ObjectRef{older}}) == "" {
		t.Fatal("another generation accepted")
	}
	if report(Observation{IngressBackends: []ObjectRef{ref}}) == "" {
		t.Fatal("a removed Task accepted as a backend")
	}
	if why := report(Observation{IngressDrained: []ObjectRef{ref}}); why != "" {
		t.Fatal(why)
	}
	x.save(x.e.Observe(x.e.Revision(), last, x.now))
	x.sync()
	restores(t, x)
	if x.a.CanRetire(workerKey) {
		t.Fatal("stopped while the other listener had not drained it")
	}
	reportHeld(t, x)
	restores(t, x)
	if !x.a.CanRetire(workerKey) {
		t.Fatal(x.a.retireBlock(workerKey))
	}
}

// A deploy that arrives while a listener's drain of the removed service is
// still awaited is refused; once that service has stopped, a takeover goes on
// from a record that no longer names it.
func TestTakeoverAfterAListenerDrainedARemovedService(t *testing.T) {
	x := prunedFromSharedLine(t, lineB)
	reportHeld(t, x)
	fix := func(input *Compose) {
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		input.Services["web"] = web
	}
	_, _, err := nextDeploy(t, x, "fix", true, fix)
	refused(t, err, "TAKEOVER_PAST_FIRST_WAVE")
	closeReplacementWave(t, x)
	restores(t, x)
	applyReplacementWave(t, x)
	reportListeners(t, x)
	reportHeld(t, x)
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	applyReplacementWave(t, x)
	surged := ""
	for _, key := range x.e.d.Replacement.Plan.Waves[x.e.d.Replacement.Wave].Tasks {
		if stage, _ := x.e.Stage(key); stage.Result != nil {
			surged = key
		}
	}
	x.observe(surged, false, false)
	x.sync()
	restores(t, x)
	next, b, err := nextDeploy(t, x, "fix", true, fix)
	if err != nil {
		t.Fatal(err)
	}
	x.keep(next, nil)
	x.b = b
	x.e, _ = x.a.Execution()
	applyReplacementWave(t, x)
	x.observe(surged, true, false)
	x.sync()
	closeAbandoned(t, x)
	finishPruned(t, x)
	allRemoved(t, x, workerKey)
}
