// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"testing"
)

// Replacing a Task that ran once and exited leaves the Tasks that waited for
// it running; a Task that must stay healthy takes its dependents with it.
func TestCompletedDependencyOrdersOnlyTheStart(t *testing.T) {
	for condition, held := range map[Condition]bool{Completed: false, Healthy: true} {
		var a Inventory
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
