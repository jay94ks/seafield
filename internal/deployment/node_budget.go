// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/membudget"
)

// MemoryClaim is what one Task or Registry of an app holds or held.
type MemoryClaim struct {
	Key string
	// Node and Memory are what the claim was planned with.
	Node   string
	Memory uint64
	// HeldNode and Held are the live reservation of Key, none when Held is 0.
	HeldNode string
	Held     uint64
	// Removed is set when the resource was taken down, and RemovedAt is the
	// revision of the retirement that did it.
	Removed   bool
	RemovedAt uint64
}

// MemoryClaims lists the Tasks and Registries the app has claimed.
func (a Inventory) MemoryClaims() []MemoryClaim {
	var out []MemoryClaim
	for _, c := range a.d.Claims {
		if c.Step.Kind != "task" && c.Step.Kind != "registry" {
			continue
		}
		need, err := stepNeed(c.Step)
		if err != nil {
			continue
		}
		m := MemoryClaim{Key: c.Step.Key, Node: c.Step.Node, Memory: need.Memory, Removed: c.Removed}
		if c.Removal != nil {
			m.RemovedAt = c.Removal.Revision
		}
		out = append(out, m)
	}
	return out
}

// nodeMemory is one node's memory and swap allowances of an app, in the
// three states the budget verdict compares.
type nodeMemory struct{ planned, plannedSwap, held, heldSwap, heldPlan, heldPlanSwap, prior, priorSwap uint64 }

// validateNodeBudget judges the workload memory budget by the sum a node
// holds after the plan: what it holds now, less what this app holds there for
// the plan's own services, plus what the plan asks. It passes when that sum
// is within the budget, or when the app takes no more on the node than it
// holds there now or held there before it was taken down, so a change that
// does not grow and a taken down app are never refused.
func validateNodeBudget(b Blueprint, ctx PlanningContext, needs map[string]workload.Resources) error {
	var claims []MemoryClaim
	if ctx.AppMemory != nil {
		claims = ctx.AppMemory(b.d.Tenant, b.d.App)
	}
	lastRemoval := uint64(0)
	for _, c := range claims {
		if c.Removed {
			lastRemoval = max(lastRemoval, c.RemovedAt)
		}
	}
	nodes := map[string]*nodeMemory{}
	at := func(node string) *nodeMemory {
		if nodes[node] == nil {
			nodes[node] = &nodeMemory{}
		}
		return nodes[node]
	}
	planned := map[string]string{}
	first := map[string]string{}
	for _, s := range b.d.Steps {
		if s.Kind != "task" && s.Kind != "registry" {
			continue
		}
		planned[s.Key] = s.Node
		if first[s.Node] == "" {
			first[s.Node] = s.Key
		}
		v := at(s.Node)
		v.planned += needs[s.Key].Memory
		v.plannedSwap += membudget.Allowance(needs[s.Key].Memory, ctx.Budgets[s.Node].Swap)
	}
	for _, c := range claims {
		node, inPlan := planned[c.Key]
		if c.Held > 0 {
			v, swap := at(c.HeldNode), membudget.Allowance(c.Held, ctx.Budgets[c.HeldNode].Swap)
			v.held, v.heldSwap = v.held+c.Held, v.heldSwap+swap
			if inPlan && node == c.HeldNode {
				v.heldPlan, v.heldPlanSwap = v.heldPlan+c.Held, v.heldPlanSwap+swap
			}
		}
		if inPlan || c.Removed && c.RemovedAt == lastRemoval {
			v := at(c.Node)
			v.prior += c.Memory
			v.priorSwap += membudget.Allowance(c.Memory, ctx.Budgets[c.Node].Swap)
		}
	}
	ids := mapKeys(nodes)
	slices.Sort(ids)
	for _, id := range ids {
		budget, ok := ctx.Budgets[id]
		v := nodes[id]
		if !ok || first[id] == "" {
			continue
		}
		judge := func(resource string, total, sum, held, heldPlan, planned, prior uint64) error {
			after := sum - min(sum, heldPlan) + planned
			app := held - min(held, heldPlan) + planned
			if after <= total || app <= max(held, prior) {
				return nil
			}
			return &InputError{Code: "NODE_CAPACITY", Path: first[id], Budget: fmt.Sprintf("node %s: %s budget %d MiB, %d MiB after this deploy, %d MiB over", ctx.nodeName(id), resource, total>>20, after>>20, (after-total+1<<20-1)>>20)}
		}
		if err := judge("memory", budget.Total, budget.Held, v.held, v.heldPlan, v.planned, v.prior); err != nil {
			return err
		}
		if err := judge("swap", budget.Swap, budget.SwapUsed, v.heldSwap, v.heldPlanSwap, v.plannedSwap, v.priorSwap); err != nil {
			return err
		}
	}
	return nil
}

func (ctx PlanningContext) nodeName(id string) string {
	for name, node := range ctx.NodeNames {
		if node == id {
			return name
		}
	}
	return id
}
