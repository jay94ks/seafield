// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"
)

// With app-oneshot-edge, replacing a Task that ran once and exited leaves the
// Tasks that waited for it running; without it, or for a Task that must stay
// healthy, the dependents go with it.
func TestCompletedDependencyOrdersOnlyTheStart(t *testing.T) {
	for _, c := range []struct {
		condition Condition
		on, held  bool
	}{{Completed, true, false}, {Completed, false, true}, {Healthy, true, true}} {
		condition, held := c.condition, c.held
		a := Inventory{planRunOnce: c.on}
		a.d.Claims = []Claim{
			{Step: Step{Key: "producer", Kind: "task"}},
			{Step: Step{Key: "dependent", Kind: "task", Dependencies: []Dependency{{"producer", condition}}}},
		}
		selected, err := a.retirementSelection([]string{"producer"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if selected["dependent"] != held {
			t.Fatalf("%s: dependent selected = %v", condition, selected["dependent"])
		}
	}
}

// A node whose Task waits for a run-once producer is replaced after the
// producer's node; nodes that wait for each other keep their order.
func TestWaveNodesFollowRunOnceProducers(t *testing.T) {
	got := orderNodes([]string{"a", "b", "c"}, map[string][]string{"a": {"c"}})
	if !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatal(got)
	}
	got = orderNodes([]string{"a", "b"}, map[string][]string{"a": {"b"}, "b": {"a"}})
	if !slices.Equal(got, []string{"b", "a"}) && !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
}

// Two nodes whose Tasks each wait for a run-once producer on the other cannot
// be replaced one node at a time: the plan is refused by name.
func TestReplacementPlanRefusesNodesWaitingOnEachOthersRunOnceTasks(t *testing.T) {
	inventory, target := replacementPlanFixture(t)
	target.d.RunOnceEdges = true
	first := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
	second := ResourceKey("task", "tenant", "php-mysql", "web/"+srvB+"/r1")
	link := func(steps *Step, on string) {
		steps.Dependencies = append(steps.Dependencies, Dependency{Key: on, Condition: Completed})
	}
	link(&inventory.d.Claims[inventory.claim(first)].Step, second)
	link(&inventory.d.Claims[inventory.claim(second)].Step, first)
	for i := range target.d.Steps {
		switch target.d.Steps[i].Key {
		case first:
			link(&target.d.Steps[i], second)
		case second:
			link(&target.d.Steps[i], first)
		}
	}
	plan, err := inventory.ReplacementPlan(target, false)
	if err != nil || plan == nil || plan.BlockedCode != "ROLLING_DEPENDENCY_CONFLICT" || len(plan.Waves) != 0 {
		t.Fatal("mutual run-once waits planned as rolling", plan, err)
	}
}

// A deploy that replaces a run-once producer and, on other nodes, the services
// that waited for it goes through node by node and ends; without the verdict it
// is refused. A change of the producer alone leaves those services running.
func TestReplacementAcrossARunOnceEdge(t *testing.T) {
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	onlyDB := func(input *Compose) {
		s := input.Services["db"]
		s.Image = strings.ReplaceAll(s.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services["db"] = s
	}
	on := func(ctx *PlanningContext) { ctx.Features[FeatureRunOnceEdges] = true }
	for name, change := range map[string]func(*Compose){"all images": func(c *Compose) { changeAllImages(*c) }, "producer only": onlyDB} {
		t.Run(name, func(t *testing.T) {
			x := redeployedFixtureBegin(t, waitForExit, change, on, true)
			r := x.e.d.Replacement
			if r == nil || r.Plan.BlockedCode != "" || r.Plan.All || !slices.Contains(r.Plan.Waves[0].Tasks, db) {
				t.Fatalf("plan: %+v", r)
			}
			if name == "producer only" && (len(r.Plan.Waves) != 1 || len(r.Plan.Waves[0].Tasks) != 1) {
				t.Fatalf("a dependent is replaced with its producer: %+v", r.Plan.Waves)
			}
			x.a = x.a.WithOneShotWave(true)
			for wave := range r.Plan.Waves {
				closeReplacementWave(t, x)
				applyReplacementWave(t, x)
				if wave+1 < len(r.Plan.Waves) {
					x.keep(x.a.WithOneShotWave(true).AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
					x.e, _ = x.a.Execution()
					x.sync()
				}
			}
			x.keep(x.a.WithOneShotWave(true).AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
			x.e, _ = x.a.Execution()
			x.save(x.e.Finish(x.e.Revision(), x.now))
			x.sync()
			if x.e.Status() != "Succeeded" {
				t.Fatalf("the replacement did not finish: %s", x.e.Status())
			}
			raw, err := x.a.Encode()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeInventory(raw); err != nil {
				t.Fatal("the finished record does not decode:", err)
			}
		})
	}
	t.Run("without the verdict", func(t *testing.T) {
		inventory, target, _, _ := replacementEditFixture(t, func(c Compose) {
			waitForExit(nil, &c, nil)
		}, changeAllImages)
		plan, err := inventory.DeployReplacementPlan(target, false)
		if err != nil || plan == nil || plan.BlockedCode != "ROLLING_DEPENDENCY_CONFLICT" || target.d.RunOnceEdges {
			t.Fatalf("plan: %+v %v", plan, err)
		}
	})
}
