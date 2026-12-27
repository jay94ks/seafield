// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"
)

// A wave that stops containers first waits in "fetching" with its originals
// untouched, then stops them; every later such wave waits the same way.
func TestStopFirstWaveWaitsForImages(t *testing.T) {
	for _, on := range []bool{false, true} {
		x := runningReplacementFixtureFor(t, nil, func(ctx *PlanningContext) { ctx.Features[FeatureImageFirst] = on })
		x.e, _ = x.a.Execution()
		_, retiring := x.a.Retirement()
		wave, images, ok := x.e.Fetching()
		if !on {
			if ok || !retiring || x.e.d.Replacement.Phase != phaseRetiring || x.e.d.Replacement.ImageFirst {
				t.Fatal("without the feature the originals stop at once", x.e.d.Replacement.Phase)
			}
			continue
		}
		if !ok || retiring || wave != 1 || len(images) == 0 {
			t.Fatal("the first wave does not wait", x.e.d.Replacement.Phase, wave, images, retiring)
		}
		for _, image := range images {
			if !image.Original || !strings.Contains(image.Image, strings.Repeat("b", 64)) {
				t.Fatalf("%+v", image)
			}
		}
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
		if _, retiring = x.a.Retirement(); !retiring || x.e.d.Replacement.Phase != phaseRetiring {
			t.Fatal("the originals are not stopped", x.e.d.Replacement.Phase)
		}
		closeReplacementWave(t, x)
		x.e, _ = x.a.Execution()
		for range x.e.d.Replacement.Plan.Waves {
			if x.e.d.Replacement.Phase != phaseApplying {
				break
			}
			applyReplacementWave(t, x)
			for _, step := range x.b.Steps() {
				if stage, _ := x.e.Stage(step.Key); step.Kind == "task" && stage.Result != nil {
					x.observe(step.Key, true, false)
				}
			}
			x.sync()
			x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
			x.e, _ = x.a.Execution()
			if x.e.d.Replacement.Phase == phaseFetching {
				// The next wave: from applying, the same wait.
				x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
				x.e, _ = x.a.Execution()
				closeReplacementWave(t, x)
				x.e, _ = x.a.Execution()
			}
		}
	}
}

// While a wave waits for its images nothing of it has started: a deploy with
// other content takes the running one over, and a down closes the originals.
func TestDeployAndDownWhileAWaveWaitsForImages(t *testing.T) {
	x := runningReplacementFixtureFor(t, nil, func(ctx *PlanningContext) { ctx.Features[FeatureImageFirst] = true })
	x.e, _ = x.a.Execution()
	if x.e.d.Replacement.Phase != phaseFetching {
		t.Fatal(x.e.d.Replacement.Phase)
	}
	next, _, err := nextDeploy(t, x, "fix", true, image("b", "c"))
	if err != nil {
		t.Fatal(err)
	}
	if got := next.ValidateRefusal(); got != "" {
		t.Fatal(got)
	}
	down, err := x.a.Retire(x.a.Revision(), x.f.c, "alice", "down", "submitter", 1, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if view, ok := down.Retirement(); !ok || len(view.Targets) == 0 || down.SurgeDownStuck() {
		t.Fatal("down while waiting", ok)
	}
}

// A replica added beside a replaced Task has no original on its server: that
// server cannot pull for it before the old container stops, while the
// replaced Task's image is checked.
func TestImagesOfAWaveThatAlsoAddsAReplica(t *testing.T) {
	node, owner := srvA, [32]byte{1}
	step := func(key string, service ComposeService) Step {
		return Step{Key: key, Kind: "task", Node: node, Owner: owner, Goal: goal(service)}
	}
	old := step("volume-service", ComposeService{Image: "old"})
	added := ComposeService{Image: "web"}
	added.Sfc.Instance = &TaskInstance{Service: "web", Node: node, Ordinal: 2}
	e := Execution{}
	e.d.Plan.Steps = []Step{step("volume-service", ComposeService{Image: "new"}), step("web-2", added)}
	e.d.Stages = []StageRecord{{Previous: &Claim{Step: old}}, {}}
	e.d.Replacement = &replacementExecution{ImageFirst: true, Phase: phaseFetching, Plan: ReplacementPlan{Waves: []ReplacementWave{{Node: node, Tasks: []string{"volume-service"}}}}}
	_, images, ok := e.Fetching()
	if !ok || len(images) != 2 || !images[0].Original || images[0].Image != "new" || images[1].Original || !e.fetches() {
		t.Fatalf("%v %+v", ok, images)
	}
}

// On a server with two waves a new Task's image is waited for only by the wave
// that starts it, so the other wave goes on while it cannot be pulled.
func TestImagesOfANewTaskOnASplitServer(t *testing.T) {
	node, owner := srvA, [32]byte{1}
	step := func(key, image string, present bool) Step {
		return Step{Key: key, Kind: "task", Node: node, Owner: owner, BasePresent: present, Goal: goal(ComposeService{Image: image})}
	}
	added := ComposeService{Image: "web"}
	added.Sfc.Instance = &TaskInstance{Service: "web", Node: node, Ordinal: 2}
	for _, consumer := range []string{"", "first"} {
		e := Execution{}
		e.d.Plan.Steps = []Step{step("first", "a", true), step("second", "b", true), {Key: "new", Kind: "task", Node: node, Owner: owner, Goal: goal(added)}}
		starts := 1 // the server's last wave
		if consumer != "" {
			e.d.Plan.Steps[0].Dependencies, starts = []Dependency{{Key: "new"}}, 0
		}
		e.d.Stages = []StageRecord{{}, {}, {}}
		e.d.Replacement = &replacementExecution{ImageFirst: true, Plan: ReplacementPlan{Waves: []ReplacementWave{{Node: node, Tasks: []string{"first"}}, {Node: node, Tasks: []string{"second"}}}}}
		for wave := range 2 {
			e.d.Replacement.Wave = wave
			got := slices.ContainsFunc(e.waveImages(), func(image FetchImage) bool { return image.Task == "new" })
			if got != (wave == starts) {
				t.Fatalf("consumer %q: wave %d waits for the new image: %v", consumer, wave, got)
			}
		}
	}
}

// redeployStopFirst deploys tagCompose again, with env added to web when set,
// without surge and with the image check.
func (x *inventoryFixture) redeployStopFirst(env string) {
	x.f.t.Helper()
	c := tagCompose(x.f.t)
	if env != "" {
		web := c.Services["web"]
		web.Environment = Environment{"MODE": env}
		c.Services["web"] = web
	}
	b, ctx := x.current(c)
	ctx.Features[FeatureTagReplan], ctx.Features[FeatureImageFirst] = true, true
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "redeploy", "submitter", 1, false))
	x.e, _ = x.a.Execution()
}

// A wave of a tag deploy waits before the tag is resolved, but there is
// nothing to pull until it is.
func TestTagDeployPullsOnlyOnceTheTagIsResolved(t *testing.T) {
	x, _ := tagFixture(t)
	x.redeployStopFirst("changed")
	if _, _, ok := x.e.Fetching(); !ok || !x.e.ImagesPending() {
		t.Fatal("not waiting with an unresolved tag", x.e.d.Replacement)
	}
	if _, _, ok := x.e.Pulling(); ok {
		t.Fatal("asks to pull a tag")
	}
	x.save(x.e.ResolveImages(x.e.Revision(), []ImageResolution{{Ref: phpTag, Digest: phpMoved}}))
	if _, images, ok := x.e.Pulling(); !ok || len(images) == 0 {
		t.Fatal("nothing to pull after the resolution")
	}
}

// A deploy held for its tags plans again once they resolve; the new plan
// waits for the images too.
func TestHeldTagDeployStillWaitsForImages(t *testing.T) {
	x, _ := tagFixture(t)
	x.redeployStopFirst("")
	if !x.e.TagHeld() {
		t.Fatal("deploy not held")
	}
	_, ctx := x.current(tagCompose(t))
	n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: phpTag, Digest: phpMoved}})
	if err != nil || next != nil {
		t.Fatal("moved tag not planned again", err)
	}
	x.keep(n, nil)
	x.e, _ = x.a.Execution()
	if _, images, ok := x.e.Pulling(); !ok || len(images) == 0 {
		t.Fatal("the new plan stops the original without the image", x.e.d.Replacement)
	}
}
