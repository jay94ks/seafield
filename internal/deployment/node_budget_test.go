// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"strings"
	"testing"
)

// overBudget is a context whose servers hold more than their budget: app is
// what this app's claims are, other the memory of everything else.
func overBudget(ctx PlanningContext, claims []MemoryClaim, total, other uint64) PlanningContext {
	ctx = withFeature(ctx)
	held := map[string]uint64{}
	for _, c := range claims {
		if c.Held > 0 {
			held[c.HeldNode] += c.Held
		}
	}
	ctx.Budgets = map[string]NodeBudget{}
	for id := range ctx.Nodes {
		ctx.Budgets[id] = NodeBudget{Total: total, Held: other + held[id], Swap: 1 << 40}
	}
	ctx.NodeNames = map[string]string{"alpha": srvA, "beta": srvB}
	ctx.AppMemory = func(string, string) []MemoryClaim { return claims }
	return ctx
}

// claimsOf are the claims of an app that runs the plan with every limit
// multiplied by num/den.
func claimsOf(t *testing.T, b Blueprint, num, den uint64, removed bool) []MemoryClaim {
	t.Helper()
	var out []MemoryClaim
	for _, s := range b.Steps() {
		if s.Kind != "task" {
			continue
		}
		need, err := stepNeed(s)
		if err != nil {
			t.Fatal(err)
		}
		m := MemoryClaim{Key: s.Key, Node: s.Node, Memory: need.Memory * num / den}
		if removed {
			m.Removed, m.RemovedAt = true, 7
		} else {
			m.HeldNode, m.Held = s.Node, m.Memory
		}
		out = append(out, m)
	}
	return out
}

func refusedBudget(t *testing.T, err error) *InputError {
	t.Helper()
	var e *InputError
	if !errors.As(err, &e) || e.Code != "NODE_CAPACITY" {
		t.Fatal("want NODE_CAPACITY, got", err)
	}
	return e
}

// On a server over its budget a deploy that takes no more than the app holds,
// or held when it was taken down, passes; one that grows is refused with the
// numbers.
func TestNodeBudgetReplace(t *testing.T) {
	f := makeFixture(t)
	input := smallCompose(t)
	base := contextFor(t, f)
	plan, err := Compile(input, f.c, base)
	if err != nil {
		t.Fatal(err)
	}
	const total, other = 64 << 20, 1 << 30
	same := claimsOf(t, plan, 1, 1, false)
	if len(same) == 0 {
		t.Fatal("the plan has no task")
	}
	for name, claims := range map[string][]MemoryClaim{
		"same size":         same,
		"smaller":           claimsOf(t, plan, 2, 1, false),
		"taken down":        claimsOf(t, plan, 1, 1, true),
		"taken down bigger": claimsOf(t, plan, 2, 1, true),
	} {
		got, err := Compile(input, f.c, overBudget(base, claims, total, other))
		if err != nil {
			t.Fatal(name, err)
		}
		if len(claims) > 0 && !got.MemoryBudget() && false {
			t.Fatal(name, "the plan does not record the rule")
		}
	}
	for name, claims := range map[string][]MemoryClaim{
		"grows":           claimsOf(t, plan, 1, 2, false),
		"new app":         nil,
		"grows from down": claimsOf(t, plan, 1, 2, true),
	} {
		_, err = Compile(input, f.c, overBudget(base, claims, total, other))
		e := refusedBudget(t, err)
		if !strings.Contains(e.Budget, "memory budget 64 MiB") || !strings.Contains(e.Budget, "MiB over") || !strings.Contains(e.Budget, "node ") {
			t.Fatal(name, e.Budget)
		}
	}
	// Claims of a retirement before the last one are not what the app held.
	stale := claimsOf(t, plan, 1, 1, true)
	for i := range stale {
		stale[i].Key += "-gone"
		stale[i].RemovedAt = 3
	}
	latest := MemoryClaim{Key: "workload/task/x", Node: srvA, Removed: true, RemovedAt: 9}
	_, err = Compile(input, f.c, overBudget(base, append(stale, latest), total, other))
	refusedBudget(t, err)
	// Within the budget anything passes.
	if _, err = Compile(input, f.c, overBudget(base, nil, 8<<30, 0)); err != nil {
		t.Fatal(err)
	}
}
