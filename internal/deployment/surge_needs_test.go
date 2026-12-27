// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// addedDependency redeploys the replica fixture with web changed and needing
// a service the deploy adds.
func addedDependency(t *testing.T, needs bool, edit func(*Compose)) *inventoryFixture {
	t.Helper()
	return redeployedFixture(t, nil, func(input *Compose) {
		addFirstService(input)
		if edit != nil {
			edit(input)
		}
	}, func(ctx *PlanningContext) {
		ctx.Features[FeatureTaskSurge] = true
		ctx.Features[FeatureSurgeNeeds] = needs
	})
}

func addFirstService(input *Compose) {
	web := input.Services["web"]
	web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
	first := web
	first.Secrets, first.Sfc.Sources, first.Environment, first.DependsOn = nil, nil, nil, nil
	first.Sfc.Readiness = nil
	first.Sfc.Nodes = []string{srvA}
	attachment := first.Networks["app"]
	first.Networks = map[string]Attachment{"app": attachment}
	input.Services["first"] = first
	deps := Dependencies{"first": {Condition: "service_started"}}
	for name, d := range web.DependsOn {
		deps[name] = d
	}
	web.DependsOn = deps
	input.Services["web"] = web
}

func finishWaves(t *testing.T, x *inventoryFixture) {
	t.Helper()
	for i := 0; i < 16 && x.e.d.Replacement.Phase != phaseComplete; i++ {
		if x.e.d.Replacement.Phase == phaseRetiring {
			closeSurgeWave(t, x)
			continue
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
	}
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		for _, s := range x.b.Steps() {
			stage, _ := x.e.Stage(s.Key)
			if stage.Result == nil {
				t.Log("not applied:", s.Key, x.e.ReplacementAllows(s.Key), stage.Command != nil)
			}
		}
		t.Fatal("the deploy did not finish", x.e.Status())
	}
}

// A surge wave also runs the new service its Tasks depend on.
func TestSurgeRunsTheNewServiceItsTasksNeed(t *testing.T) {
	x := addedDependency(t, true, nil)
	if !x.e.d.Replacement.SurgeNeeds || x.e.d.Replacement.Phase != phaseSurging {
		t.Fatalf("plan %+v", x.e.d.Replacement)
	}
	finishWaves(t, x)
}

// Without the feature the rollout record is unmarked and the new service is
// held, as before.
func TestSurgeHoldsTheNewServiceWithoutTheFeature(t *testing.T) {
	x := addedDependency(t, false, nil)
	first := ResourceKey("task", "tenant", "php-mysql", "first/"+srvA+"/r1")
	if x.e.d.Replacement.SurgeNeeds || x.e.ReplacementAllows(first) {
		t.Fatal("the old rule changed")
	}
}

// A new service whose replaced dependency is in a later wave is refused at
// the plan.
func TestSurgeNewServiceNeedingALaterWaveIsRefused(t *testing.T) {
	var planning PlanningContext
	var next Compose
	x := redeployedFixtureIn(t, func(_ *fixture, input *Compose, ctx *PlanningContext) {
		planning = *ctx
		raw, _ := json.Marshal(input)
		_ = json.Unmarshal(raw, &next)
	}, addFirstService, func(ctx *PlanningContext) {
		ctx.Features[FeatureTaskSurge], ctx.Features[FeatureSurgeNeeds] = true, true
	})
	finishWaves(t, x)
	addFirstService(&next)
	db := next.Services["db"]
	db.Environment = map[string]string{"MODE": "two"}
	next.Services["db"] = db
	b, err := CompileApp(next, x.f.c, planning)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := x.a.DeployReplacementPlan(b, false)
	if err != nil || plan == nil || plan.BlockedCode != "ROLLING_DEPENDENCY_CONFLICT" {
		t.Fatalf("plan %+v %v", plan, err)
	}
}

// The new service's command is refused: the originals keep running.
func TestSurgeNewServiceRefused(t *testing.T) {
	x := addedDependency(t, true, nil)
	first := ResourceKey("task", "tenant", "php-mysql", "first/"+srvA+"/r1")
	for i := 0; i < 64; i++ {
		done := false
		for _, s := range x.b.Steps() {
			stage, _ := x.e.Stage(s.Key)
			if stage.Command != nil || !x.e.ReplacementAllows(s.Key) {
				continue
			}
			if _, _, err := x.e.Prepare(x.f.c, x.e.Revision(), s.Key, x.shared.Object(s.Key), x.now); err != nil {
				continue
			}
			if s.Key == first {
				x.prepare(first)
				cmd := x.send(first)
				shared, result, err := state.ApplyChecked(x.shared, x.shared.Index()+1, cmd, func(state.State, state.State, state.Command) error { return errors.New("refused") })
				if err != nil {
					t.Fatal(err)
				}
				x.shared = shared
				x.save(x.e.Commit(x.e.Revision(), first, cmd, result))
			} else {
				x.completeStep(s.Key)
			}
			x.sync()
			done = true
		}
		if !done {
			break
		}
	}
	if x.e.Status() != "Failed" {
		t.Fatal("status", x.e.Status())
	}
	for _, c := range x.a.Claims() {
		if strings.Contains(c.Step.Key, "/web/") && c.Step.Kind == "task" && c.Removed {
			t.Fatal("an original was removed", c.Step.Key)
		}
	}
	if _, err := x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now); err == nil {
		t.Fatal("the failed wave went on to stop the originals")
	}
	if _, retiring := x.a.Retirement(); retiring {
		t.Fatal("a retirement of the originals began")
	}
}

// A service that gets its first secret in a surge: the new inputs stage runs
// with the new generation, and only with the feature.
func TestSurgeRunsTheFirstInputsStage(t *testing.T) {
	for name, needs := range map[string]bool{"with the feature": true, "without it": false} {
		t.Run(name, func(t *testing.T) {
			var secrets []ComposeService
			x := redeployedFixture(t, func(input *Compose) {
				web := input.Services["web"]
				secrets = append(secrets, web)
				web.Secrets, web.Sfc.Sources = nil, nil
				web.Environment = map[string]string{"DB_HOST": "db"}
				input.Services["web"] = web
			}, func(input *Compose) {
				web := secrets[0]
				web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
				input.Services["web"] = web
			}, func(ctx *PlanningContext) {
				ctx.Features[FeatureTaskSurge] = true
				ctx.Features[FeatureSurgeNeeds] = needs
			})
			var inputs []string
			for _, step := range x.b.Steps() {
				if stage, _ := x.e.Stage(step.Key); step.Kind == "inputs" && stage.Previous == nil && step.Node == srvA {
					inputs = append(inputs, step.Key)
				}
			}
			if x.e.d.Replacement.Phase != phaseSurging || len(inputs) == 0 {
				t.Fatalf("no new inputs stage in a surge: %v %+v", inputs, x.e.d.Replacement)
			}
			if x.e.ReplacementAllows(inputs[0]) != needs {
				t.Fatal("inputs stage allowed", !needs)
			}
			if needs {
				finishWaves(t, x)
			}
		})
	}
}

// The added service has a secret of its own: its new inputs stage runs with
// it.
func TestSurgeRunsTheAddedServicesInputs(t *testing.T) {
	x := addedDependency(t, true, func(input *Compose) {
		web, first := input.Services["web"], input.Services["first"]
		first.Secrets, first.Sfc.Sources, first.Environment = web.Secrets, web.Sfc.Sources, web.Environment
		input.Services["first"] = first
	})
	finishWaves(t, x)
}
