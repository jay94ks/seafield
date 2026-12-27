// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

func withFeature(ctx PlanningContext) PlanningContext {
	f := map[string]bool{FeatureMemoryBudget: true}
	for k, v := range ctx.Features {
		f[k] = v
	}
	ctx.Features = f
	return ctx
}

func budgetFor(ctx PlanningContext, ram, swap, used uint64) PlanningContext {
	ctx.Budgets = map[string]NodeBudget{}
	for n := range ctx.Nodes {
		ctx.Budgets[n] = NodeBudget{Total: ram, Swap: swap, SwapUsed: used}
	}
	return ctx
}

// A node that committed its hardware has a RAM and swap budget, but only a
// plan whose entry names workload-memory-budget applies it; without the
// feature the verdict is the old one whatever rows exist, so every server
// decides the same way.
func TestPlanMemoryBudgetFollowsTheFeature(t *testing.T) {
	f := makeFixture(t)
	input := smallCompose(t)
	base := contextFor(t, f)
	if _, err := Compile(input, f.c, base); err != nil {
		t.Fatal("baseline", err)
	}
	full := budgetFor(base, 1<<30, 1<<20, 1<<20) // swap budget used up, tiny RAM
	// Without the feature the budget is ignored.
	b, err := Compile(input, f.c, full)
	if err != nil || b.MemoryBudget() {
		t.Fatal("a plan without the feature used the budget", err)
	}
	// With it a full swap budget refuses, and a tiny RAM budget refuses.
	full = withFeature(full)
	if _, err = Compile(input, f.c, full); err == nil || !strings.Contains(err.Error(), "NODE_CAPACITY") {
		t.Fatal("a full swap budget took the plan", err)
	}
	roomy := budgetFor(base, 4<<30, 4<<30, 0)
	roomy = withFeature(roomy)
	b, err = Compile(input, f.c, roomy)
	if err != nil || !b.MemoryBudget() {
		t.Fatal("a roomy budget refused the plan or was not recorded", err)
	}
	// A node already over its swap budget takes no new workload.
	over := budgetFor(base, 4<<30, 1<<20, 2<<20)
	over = withFeature(over)
	if _, err = Compile(input, f.c, over); err == nil || !strings.Contains(err.Error(), "NODE_CAPACITY") {
		t.Fatal("a node over its swap budget took the plan", err)
	}
	// With the feature but no node budget the plan is the old plan.
	none := base
	none = withFeature(none)
	if b, err = Compile(input, f.c, none); err != nil || b.MemoryBudget() {
		t.Fatal("no budget, but the plan records one", err)
	}
}
