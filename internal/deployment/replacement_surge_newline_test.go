// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/ed25519"
	"maps"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/schema"
)

// surgeFlags are the features a surge deploy has on a current cluster.
func surgeFlags(ctx *PlanningContext) {
	for _, feature := range []string{FeatureTaskSurge, FeatureWaveSplit, FeatureWaveSplitAdded, FeatureSurgeNeeds, FeatureSurgeIngress} {
		ctx.Features[feature] = true
	}
}

// newLine redeploys new images together with a first line on server added,
// next to the line the app already has on server kept.
func newLine(t *testing.T, kept, added string, feature, changeKept bool) *inventoryFixture {
	t.Helper()
	return newLineOf(t, kept, added, false, feature, changeKept)
}

// newLineOf is newLine whose app, when tagged, keeps a database that names a
// tag: the redeploy is then held until the tag is resolved.
func newLineOf(t *testing.T, kept, added string, tagged, feature, changeKept bool) *inventoryFixture {
	t.Helper()
	runtime := IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}
	route := func(id, node string) IngressRouteDeclaration {
		return IngressRouteDeclaration{ID: id, Host: id + ".test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz", Node: node}
	}
	return redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		if tagged {
			db := input.Services["db"]
			db.Image = dbTag
			input.Services["db"] = db
		}
		input.Sfc.Ingress = &IngressDeclaration{Node: kept, Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: runtime, Routes: []IngressRouteDeclaration{route("old", kept)}}
	}, func(input *Compose) {
		web := input.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services["web"] = web
		ingress := *input.Sfc.Ingress
		ingress.Routes = []IngressRouteDeclaration{route("old", kept), route("new", added)}
		if changeKept {
			ingress.Routes[0].Host = "renamed.test"
		}
		input.Sfc.Ingress = &ingress
	}, func(ctx *PlanningContext) {
		surgeFlags(ctx)
		ctx.Features[FeatureSurgeNewListener] = feature
		ctx.Features[FeatureTagReplan] = tagged
	}, true)
}

func listenerOn(x *inventoryFixture, node string) int {
	for i, step := range x.e.d.Plan.Steps {
		if step.Kind == "ingress" && step.Node == node {
			return i
		}
	}
	return -1
}

// sendKeptListeners prepares the changed listeners whose committed one stood
// in through the wave: preparing one drops its report, which the inventory
// takes in before the new listener reports.
func sendKeptListeners(x *inventoryFixture) {
	for _, step := range x.e.Steps() {
		if stage, _ := x.e.Stage(step.Key); stage.Command == nil && stage.Kept != nil && x.e.ReplacementAllows(step.Key) {
			x.prepare(step.Key)
			x.sync()
			cmd := x.send(step.Key)
			x.save(x.e.Commit(x.e.Revision(), step.Key, cmd, x.apply(cmd)))
			x.flushReady()
			x.sync()
		}
	}
}

// A listener the deploy adds is not sent while the originals run, so a surge
// wave does not wait for it; it is sent once they stopped and reports before
// the deploy succeeds.
func TestSurgeDoesNotWaitForAListenerItAdds(t *testing.T) {
	for name, c := range map[string]struct {
		kept, added string
		changeKept  bool
	}{
		"new line on the second wave's server": {kept: srvA, added: srvB},
		"new line on the first wave's server":  {kept: srvB, added: srvA},
		"the old line changes too":             {kept: srvA, added: srvB, changeKept: true},
	} {
		t.Run(name, func(t *testing.T) {
			x := newLine(t, c.kept, c.added, true, c.changeKept)
			added := listenerOn(x, c.added)
			r := x.e.d.Replacement
			if added < 0 || r == nil || !r.SurgeNewListener {
				t.Fatalf("no new listener or replacement: %d %+v", added, r)
			}
			key := x.e.d.Plan.Steps[added].Key
			finishWithNewListener(t, x, key)
		})
	}
}

// finishWithNewListener runs every surge wave and finishes the deploy, whose
// added listener has key.
func finishWithNewListener(t *testing.T, x *inventoryFixture, key string) {
	t.Helper()
	r := x.e.d.Replacement
	for wave := range r.Plan.Waves {
		reportListeners(t, x)
		applyReplacementWave(t, x)
		reportListeners(t, x)
		if !x.a.ReplacementReady(x.now) {
			t.Fatal("the wave is not released", wave, x.e.SurgeWaiting(x.now))
		}
		if w := x.e.SurgeWaiting(x.now); len(w) != 0 {
			t.Fatal("shown to wait although the wave is ready", w)
		}
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
		closeSurgeWave(t, x)
		sendKeptListeners(x)
		applyReplacementWave(t, x)
		reportListeners(t, x)
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
	}
	applyReplacementWave(t, x)
	reportListeners(t, x)
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if stage, _ := x.e.Stage(key); x.e.Status() != "Succeeded" || stage.Result == nil || stage.Observation == nil {
		t.Fatalf("status %s, new listener %+v", x.e.Status(), stage)
	}
}

// A deploy that hangs on the added listener is taken over by one planned with
// the feature, with the added line kept or dropped.
func TestTakeoverOfADeployWaitingForAnAddedListener(t *testing.T) {
	for name, drop := range map[string]bool{"the line stays": false, "the line is dropped": true} {
		t.Run(name, func(t *testing.T) {
			x := newLine(t, srvA, srvB, false, false)
			reportListeners(t, x)
			applyReplacementWave(t, x)
			reportListeners(t, x)
			if x.a.ReplacementReady(x.now) {
				t.Fatal("the deploy does not hang")
			}
			surgeFlags(&x.ctx)
			x.ctx.Features[FeatureSurgeNewListener] = true
			x.ctx.Promoted = x.a.TakeoverPromotes()
			holdCurrentAddresses(x)
			next, b, err := nextDeploy(t, x, "fix", true, func(input *Compose) {
				image("b", "c")(input)
				if drop {
					ingress := *input.Sfc.Ingress
					ingress.Routes = ingress.Routes[:1]
					input.Sfc.Ingress = &ingress
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			x.keep(next, nil)
			x.b = b
			x.e, _ = x.a.Execution()
			applyReplacementWave(t, x)
			for _, key := range x.e.AbandonedOpen() {
				at, _ := x.e.Stage(key)
				generation := at.Abandoned.Result.Generation
				owner := x.f.na
				if x.e.d.Plan.Steps[x.e.index(key)].Owner == public(x.f.nb) {
					owner = x.f.nb
				}
				x.keep(x.a.AbandonedGone(x.a.Revision(), key, generation, ed25519.Sign(owner, schema.GoneBytes(x.a.d.Cluster, key, generation, []byte(at.Abandoned.Command.Value)))))
				x.e, _ = x.a.Execution()
			}
			finishWithNewListener(t, x, x.e.d.Plan.Steps[listenerOn(x, srvA)].Key)
		})
	}
}

// Without app-surge-new-listener the wave waits for the listener, as a plan
// recorded before the feature does on replay.
func TestSurgeWaitsForAnAddedListenerWithoutTheFeature(t *testing.T) {
	x := newLine(t, srvA, srvB, false, false)
	reportListeners(t, x)
	applyReplacementWave(t, x)
	reportListeners(t, x)
	w := strings.Join(x.e.SurgeWaiting(x.now), "; ")
	if x.a.ReplacementReady(x.now) || !strings.Contains(w, x.e.d.Plan.Steps[listenerOn(x, srvB)].Key+" on "+srvB+" has no current report") {
		t.Fatal("waits:", w)
	}
}

// A deploy held for its tags is planned again with what its begin entry
// named: the report that resolves the tags does not carry it.
func TestSurgeSkipsAnAddedListenerThroughTheTagHold(t *testing.T) {
	for name, feature := range map[string]bool{"begun with the feature": true, "begun without it": false} {
		t.Run(name, func(t *testing.T) {
			x := newLineOf(t, srvA, srvB, true, feature, false)
			if !x.e.TagHeld() || x.e.d.TagHold.SurgeNewListener != feature {
				t.Fatalf("held %v %+v", x.e.TagHeld(), x.e.d.TagHold)
			}
			ctx := x.ctx
			ctx.Features = maps.Clone(ctx.Features)
			delete(ctx.Features, FeatureSurgeNewListener)
			ctx.Features[FeatureTagHoldPlan] = true
			n, again, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: dbTag, Digest: dbRunning}})
			if err != nil || again != nil {
				t.Fatal("not planned again", again, err)
			}
			x.keep(n, nil)
			x.e, _ = x.a.Execution()
			x.b = x.e.Blueprint()
			added := listenerOn(x, srvB)
			if r := x.e.d.Replacement; added < 0 || r == nil || r.SurgeNewListener != feature {
				t.Fatalf("no new listener or replacement: %d %+v", added, r)
			}
			key := x.e.d.Plan.Steps[added].Key
			if feature {
				finishWithNewListener(t, x, key)
				return
			}
			reportListeners(t, x)
			applyReplacementWave(t, x)
			reportListeners(t, x)
			w := strings.Join(x.e.SurgeWaiting(x.now), "; ")
			if x.a.ReplacementReady(x.now) || !strings.Contains(w, key+" on "+srvB+" has no current report") {
				t.Fatal("waits:", w)
			}
		})
	}
}
