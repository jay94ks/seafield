// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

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

// A whole replacement with a Task that runs once ends when that Task
// completed. The same stored state ends with the verdict and stays pending
// without it.
func TestReplaceAllEndsWithAnExitedOneShotTask(t *testing.T) {
	x := redeployedFixtureBegin(t, waitForExit, func(input *Compose) { changeAllImages(*input) }, func(ctx *PlanningContext) { ctx.Features[FeatureReplaceAll] = true }, true)
	if r := x.e.d.Replacement; r == nil || !r.Plan.All {
		t.Fatalf("not a whole replacement: %+v", r)
	}
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	if i := x.e.index(db); x.e.d.Plan.Steps[i].Completion != Completed || !x.e.satisfies(i, Completed, x.now) {
		t.Fatal("db did not run and exit")
	}
	if x.a.ReplacementReady(x.now) {
		t.Fatal("ready without the verdict")
	}
	if _, err := x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now); err == nil {
		t.Fatal("advanced without the verdict")
	}
	x.keep(x.a.WithOneShotWave(true).AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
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
	a := x.a.WithOneShotWave(true)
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
		if a.waveTaskReady(e, i, x.now) {
			t.Fatalf("a one-shot Task that %s let the wave go on", name)
		}
	}
}
