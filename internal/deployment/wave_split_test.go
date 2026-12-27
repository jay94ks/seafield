// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// besideAVolume runs the replica fixture with a second service on node-a that
// mounts a volume, then changes the images of both.
func besideAVolume(t *testing.T, first, then func(*Compose), features ...string) *inventoryFixture {
	t.Helper()
	image := func(input *Compose, name string) {
		s := input.Services[name]
		s.Image = strings.ReplaceAll(s.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services[name] = s
	}
	return redeployedFixtureIn(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		side := input.Services["web"]
		side.Secrets, side.Sfc.Sources, side.Environment, side.DependsOn = nil, nil, nil, nil
		side.Sfc.Readiness = nil
		side.Sfc.Node, side.Sfc.Nodes, side.Sfc.PerNode = "", []string{srvA}, 1
		side.Networks = map[string]Attachment{"app": side.Networks["app"]}
		volume := input.Volumes["mysql-data"]
		volume.Name, volume.External, volume.Sfc.Node = "side-data", false, srvA
		input.Volumes["side-data"] = volume
		side.Volumes = []Mount{{Type: "volume", Source: "side-data", Target: "/data"}}
		input.Services["side"] = side
		if first != nil {
			first(input)
		}
	}, func(input *Compose) {
		image(input, "web")
		image(input, "side")
		if then != nil {
			then(input)
		}
	}, func(ctx *PlanningContext) {
		ctx.Features[FeatureTaskSurge] = true
		for _, name := range features {
			ctx.Features[name] = true
		}
	})
}

func wavesOf(x *inventoryFixture, node string) []ReplacementWave {
	var out []ReplacementWave
	for _, wave := range x.e.d.Replacement.Plan.Waves {
		if wave.Node == node {
			out = append(out, wave)
		}
	}
	return out
}

var (
	sideKey = ResourceKey("task", "tenant", "php-mysql", "side/"+srvA+"/r1")
	webAKey = ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
)

// The Task that may run twice surges before the one with the volume stops.
func TestWaveSplitKeepsTheOtherServiceOfAVolumeServer(t *testing.T) {
	x := besideAVolume(t, nil, nil)
	waves := wavesOf(x, srvA)
	if len(waves) != 2 || !waves[0].Surge || waves[1].Surge || !slices.Equal(waves[0].Tasks, []string{webAKey}) || !slices.Equal(waves[1].Tasks, []string{sideKey}) {
		t.Fatalf("waves %+v", waves)
	}
	if !x.e.d.Replacement.Plan.Valid("tenant", "php-mysql") {
		t.Fatal("the plan is not valid")
	}
}

// runSplit runs every wave of a rollout to the end of its deploy.
func runSplit(t *testing.T, x *inventoryFixture) {
	t.Helper()
	for i := 0; i < 32 && x.e.d.Replacement.Phase != phaseComplete; i++ {
		if x.e.d.Replacement.Phase == phaseRetiring {
			if x.e.d.Replacement.surgeWave() {
				closeSurgeWave(t, x)
			} else {
				closeReplacementWave(t, x)
			}
			continue
		}
		applyReplacementWave(t, x)
		for _, step := range x.b.Steps() {
			if stage, _ := x.e.Stage(step.Key); step.Kind == "task" && stage.Result != nil {
				x.observe(step.Key, true, false)
			}
		}
		for _, step := range x.b.Steps() {
			if step.Kind == "ingress" && len(step.Identity) != 0 {
				x.observe(step.Key, true, false)
			}
		}
		x.sync()
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
	}
	if x.e.d.Replacement.Phase != phaseComplete {
		t.Fatalf("the rollout stopped at wave %d in %s", x.e.d.Replacement.Wave, x.e.d.Replacement.Phase)
	}
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatal(x.e.Status())
	}
}

// A Task another one needs stops and starts in the split server's first wave,
// with the new inputs of its first secret.
func TestWaveSplitRunsTheStoppingTaskFirst(t *testing.T) {
	for name, secret := range map[string]bool{"plain": false, "with a first secret": true} {
		t.Run(name, func(t *testing.T) { stoppingFirst(t, secret) })
	}
}

func stoppingFirst(t *testing.T, secret bool) {
	t.Helper()
	x := besideAVolume(t, nil, func(input *Compose) {
		web := input.Services["web"]
		deps := Dependencies{"side": {Condition: "service_started"}}
		maps.Copy(deps, web.DependsOn)
		web.DependsOn = deps
		input.Services["web"] = web
		if secret {
			side := input.Services["side"]
			side.Secrets = web.Secrets
			input.Services["side"] = side
		}
	})
	if waves := wavesOf(x, srvA); len(waves) != 2 || waves[0].Surge || !slices.Equal(waves[0].Tasks, []string{sideKey}) {
		t.Fatalf("waves %+v", waves)
	}
	runSplit(t, x)
}

// The first wave does not wait for the Task the second one replaces.
func TestWaveSplitDoesNotWaitForTheOtherWave(t *testing.T) {
	x := besideAVolume(t, nil, nil)
	runSplit(t, x)
}

// A server that gets a new Task is split too, also when a Task of either wave
// waits for it.
func TestWaveSplitOfAServerWithANewTask(t *testing.T) {
	for _, tc := range []struct{ name, consumer string }{
		{"nothing waits for it", ""},
		{"the surging Task needs it", "web"},
		{"the Task with the volume needs it", "side"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := besideAVolume(t, nil, func(input *Compose) {
				extra := input.Services["web"]
				extra.Secrets, extra.Sfc.Sources, extra.Environment, extra.DependsOn = nil, nil, nil, nil
				extra.Sfc.Readiness = nil
				extra.Sfc.Nodes = []string{srvA}
				extra.Networks = map[string]Attachment{"app": extra.Networks["app"]}
				input.Services["extra"] = extra
				if tc.consumer != "" {
					consumer := input.Services[tc.consumer]
					deps := Dependencies{"extra": {Condition: "service_started"}}
					maps.Copy(deps, consumer.DependsOn)
					consumer.DependsOn = deps
					input.Services[tc.consumer] = consumer
				}
			})
			if waves := wavesOf(x, srvA); len(waves) != 2 {
				t.Fatalf("waves %+v", waves)
			}
			runSplit(t, x)
		})
	}
}

// A prune beside a split server. A service that left the file and ties to no
// other stops last, in the Close wave. One that depends on the surging service
// stops first, in a Close wave in front, and the server stays split.
func TestWaveSplitWithAPrunedService(t *testing.T) {
	for _, tc := range []struct {
		name, dependsOn string
		closing         func(ReplacementPlan) int
	}{
		{"nothing ties it to the others", "", func(p ReplacementPlan) int { return len(p.Waves) - 1 }},
		{"it depends on the surging one", "web", func(ReplacementPlan) int { return 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := besideAVolume(t, func(input *Compose) {
				extra := input.Services["web"]
				extra.Secrets, extra.Sfc.Sources, extra.Environment, extra.DependsOn = nil, nil, nil, nil
				extra.Sfc.Readiness = nil
				extra.Sfc.Nodes = []string{srvA}
				extra.Networks = map[string]Attachment{"app": extra.Networks["app"]}
				if tc.dependsOn != "" {
					extra.DependsOn = Dependencies{tc.dependsOn: {Condition: "service_started"}}
				}
				input.Services["extra"] = extra
			}, func(input *Compose) { delete(input.Services, "extra") }, "test-prune")
			plan := x.e.d.Replacement.Plan
			if waves := wavesOf(x, srvA); len(waves) != 2 || !plan.Waves[tc.closing(plan)].Close {
				t.Fatalf("waves %+v", plan.Waves)
			}
			if !plan.Valid("tenant", "php-mysql") {
				t.Fatal("the plan is not valid")
			}
			runSplit(t, x)
		})
	}
}

func TestWaveSplitPlanValidity(t *testing.T) {
	x := besideAVolume(t, nil, nil)
	plan := x.e.d.Replacement.Plan
	change := func(edit func([]ReplacementWave) []ReplacementWave) bool {
		out := plan
		out.Waves = edit(slices.Clone(plan.Waves))
		return out.Valid("tenant", "php-mysql")
	}
	at := slices.IndexFunc(plan.Waves, func(w ReplacementWave) bool { return w.Node == srvA && !w.Surge })
	if change(func(w []ReplacementWave) []ReplacementWave { w[at].Surge = true; return w }) {
		t.Fatal("two surge waves of one server")
	}
	if change(func(w []ReplacementWave) []ReplacementWave { return append(w, w[at]) }) {
		t.Fatal("three waves of one server")
	}
}

// A deploy held for its tags is planned again once they are resolved; the new
// plan splits the server's wave like the first one would have. The Task whose
// tag moved keeps its address, so it stops first beside the Volume's Task.
func TestWaveSplitHoldsThroughTheTagReplan(t *testing.T) {
	document := func(digit string) Compose {
		c := tagCompose(t)
		add := func(name, address string) ComposeService {
			s := c.Services["web"]
			s.Image = "docker.io/library/" + name + "@sha256:" + strings.Repeat(digit, 64)
			s.Secrets, s.Sfc.Sources, s.Environment, s.DependsOn = nil, nil, nil, nil
			s.Sfc.Readiness = nil
			attachment := s.Networks["app"]
			attachment.IPv4 = address
			s.Networks = map[string]Attachment{"app": attachment}
			return s
		}
		volume := c.Volumes["mysql-data"]
		volume.Name, volume.External, volume.Sfc.Node = "side-data", false, srvA
		c.Volumes["side-data"] = volume
		side := add("side", "10.240.10.11")
		side.Volumes = []Mount{{Type: "volume", Source: "side-data", Target: "/data"}}
		// The server without a Volume takes a new address each time, so it
		// can run beside its original.
		other := add("other", map[string]string{"a": "10.240.10.20"}[digit])
		c.Services["side"], c.Services["other"] = side, other
		return c
	}
	x, _ := tagFixtureOf(t, document("a"), "web", phpTag, phpRunning)
	next := document("b")
	b, ctx := x.current(next)
	ctx.Features[FeatureTaskSurge], ctx.Features[FeatureTagReplan] = true, true
	// x.current compiles without the surge's fresh addresses.
	b, err := Compile(next, x.f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "redeploy", "submitter", 1, false))
	x.e, _ = x.a.Execution()
	if !x.e.TagHeld() {
		t.Fatal("deploy not held for its tags")
	}
	_, ctx = x.current(next)
	ctx.Features[FeatureTaskSurge] = true
	n, again, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: phpTag, Digest: phpMoved}})
	if err != nil || again != nil {
		t.Fatal("moved tag not planned again", again, err)
	}
	x.keep(n, nil)
	x.e, _ = x.a.Execution()
	waves := wavesOf(x, srvA)
	other := ResourceKey("task", "tenant", "php-mysql", "other")
	if len(waves) != 2 || !waves[0].Surge || !slices.Equal(waves[0].Tasks, []string{other}) {
		t.Fatalf("waves %+v", waves)
	}
}
