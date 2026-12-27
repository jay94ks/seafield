// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"
)

// waitForExit makes every service that depends on db wait for db to exit
// with 0.
func waitForExit(_ *fixture, input *Compose, _ *PlanningContext) {
	for name, service := range input.Services {
		if _, ok := service.DependsOn["db"]; ok {
			service.DependsOn["db"] = ServiceDependency{Condition: "service_completed_successfully"}
			input.Services[name] = service
		}
	}
}

// A replacement whose first wave holds a Task that runs once goes on when that
// Task completed; the service on another node that waited for it keeps running
// until its own wave.
func TestReplacementEndsWithAnExitedOneShotTask(t *testing.T) {
	x := redeployedFixtureBegin(t, waitForExit, func(input *Compose) { changeAllImages(*input) }, func(ctx *PlanningContext) { ctx.Features[FeatureReplaceAll] = true }, true)
	if r := x.e.d.Replacement; r == nil || r.Plan.All || len(r.Plan.Waves) != 2 {
		t.Fatalf("not a rolling replacement in two waves: %+v", r)
	}
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	if i := x.e.index(db); x.e.d.Plan.Steps[i].Completion != Completed || !x.e.satisfies(i, Completed, x.now) {
		t.Fatal("db did not run and exit")
	}
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	x.sync()
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
	x.e, _ = x.a.Execution()
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatalf("the replacement did not finish: %s", x.e.Status())
	}
}

// A one-shot Task that failed or still runs holds the wave.
func TestOneShotWaveWaitsForASuccessfulExit(t *testing.T) {
	x := redeployedFixtureBegin(t, waitForExit, func(input *Compose) { changeAllImages(*input) }, func(ctx *PlanningContext) { ctx.Features[FeatureReplaceAll] = true }, true)
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	i := x.e.index(ResourceKey("task", "tenant", "php-mysql", "db"))
	for name, change := range map[string]func(*Observation){
		"failed":  func(o *Observation) { o.Exit.Code = 1 },
		"running": func(o *Observation) { o.Exit, o.Healthy = nil, true },
	} {
		e, err := x.e.clone()
		if err != nil {
			t.Fatal(err)
		}
		change(e.d.Stages[i].Observation)
		if x.a.waveTaskReady(e, i, x.now) {
			t.Fatalf("a one-shot Task that %s let the wave go on", name)
		}
	}
}

// A service made again because a healthy producer of it is replaced starts
// only after the new run-once producer of the same deploy completed.
func TestRemadeServiceWaitsForTheNewRunOnceProducer(t *testing.T) {
	prepare := func(f *fixture, input *Compose, ctx *PlanningContext) {
		waitForExit(f, input, ctx)
		cache := input.Services["db"]
		cache.Volumes, cache.DependsOn = nil, nil
		for network, attach := range cache.Networks {
			attach.IPv4, attach.IPv6 = "", ""
			cache.Networks[network] = attach
		}
		input.Services["cache"] = cache
		web := input.Services["web"]
		web.DependsOn["cache"] = ServiceDependency{Condition: "service_healthy"}
		input.Services["web"] = web
	}
	change := func(input *Compose) {
		for _, name := range []string{"db", "cache"} {
			s := input.Services[name]
			s.Image = strings.ReplaceAll(s.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
			input.Services[name] = s
		}
	}
	x := redeployedFixtureBegin(t, prepare, change, func(ctx *PlanningContext) { ctx.Features[FeatureReplaceAll] = true }, true)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	web := ""
	for _, wave := range x.e.d.Replacement.Plan.Waves {
		for _, key := range wave.Tasks {
			if slices.ContainsFunc(x.e.d.Plan.Steps[x.e.index(key)].Dependencies, func(d Dependency) bool { return d.Key == db }) {
				web = key
			}
		}
	}
	if web == "" {
		t.Fatal("the service is not made again")
	}
	if !slices.ContainsFunc(x.e.WaitingOn(web, x.now), func(text string) bool { return strings.HasPrefix(text, db+" ") }) {
		t.Fatal("the service does not wait for the new run-once producer", x.e.WaitingOn(web, x.now))
	}
}
