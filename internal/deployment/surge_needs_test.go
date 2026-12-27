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
func addedDependency(t *testing.T, edit func(*Compose)) *inventoryFixture {
	t.Helper()
	return redeployedFixture(t, nil, func(input *Compose) {
		addFirstService(input)
		if edit != nil {
			edit(input)
		}
	}, func(ctx *PlanningContext) {
		ctx.Features[FeatureTaskSurge] = true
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
	x := addedDependency(t, nil)
	if x.e.d.Replacement.Phase != phaseSurging {
		t.Fatalf("plan %+v", x.e.d.Replacement)
	}
	finishWaves(t, x)
}

func TestSurgeNewServiceNeedingALaterWaveIsRefused(t *testing.T) {
	var planning PlanningContext
	var next Compose
	x := redeployedFixtureIn(t, func(_ *fixture, input *Compose, ctx *PlanningContext) {
		planning = *ctx
		raw, _ := json.Marshal(input)
		_ = json.Unmarshal(raw, &next)
	}, addFirstService, func(ctx *PlanningContext) {
		ctx.Features[FeatureTaskSurge] = true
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
	x := addedDependency(t, nil)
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

// The added service has a secret of its own: its new inputs stage runs with
// it.
func TestSurgeRunsTheAddedServicesInputs(t *testing.T) {
	x := addedDependency(t, func(input *Compose) {
		web, first := input.Services["web"], input.Services["first"]
		first.Secrets, first.Sfc.Sources, first.Environment = web.Secrets, web.Sfc.Sources, web.Environment
		input.Services["first"] = first
	})
	finishWaves(t, x)
}
