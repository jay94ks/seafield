// SPDX-License-Identifier: Apache-2.0

// Package membudget derives a node's workload memory budget from what the
// host has, and a workload's soft limits from its memory limit. Every
// number is a ratio of an input; none is tuned to a machine. The node and
// the cluster's planner call the same functions so they cannot disagree.
package membudget

// Ratios (parts per hundred unless noted). Jay 2026-12-13: a workload may
// swap up to 25% of its memory limit; the swap budget is half of the node's
// swap (the 2026-11-27 8G of 16G); the system keeps 12% of RAM, never less
// than the smaller of a quarter of RAM and 384 MiB, never more than a
// quarter of RAM.
const (
	ReservePercent  = 12
	ReserveFloor    = 384 << 20
	SwapBudgetPct   = 50
	WorkloadSwapPct = 25
	highDivisor     = 8 // memory.high sits 1/8 below the limit
	swapHighDivisor = 8 // memory.swap.high sits 1/8 below the swap allowance
)

// Host is what the node has.
type Host struct{ RAM, Swap uint64 }

// Overrides are an administrator's values; 0 means "derive".
type Overrides struct {
	// Reserve is the RAM kept for the system (node setting).
	Reserve uint64
	// RAM and Swap cap the budget (node quota: memory without its swap
	// part, and swap).
	RAM, Swap uint64
}

// Merge combines a node's own overrides (reserve, workload swap) with the
// node quota's (RAM, swap cap): the quota caps the swap the node allows.
// The planner and the node both call it, so they derive the same budget.
func Merge(node, quota Overrides) Overrides {
	o := Overrides{Reserve: node.Reserve, RAM: quota.RAM, Swap: node.Swap}
	if quota.Swap > 0 {
		o.Swap = quota.Swap
		if node.Swap > 0 {
			o.Swap = min(o.Swap, node.Swap)
		}
	}
	return o
}

// Budget is what workloads may reserve on the node.
type Budget struct {
	Reserve uint64 // RAM kept for sfcd, sfed and the system
	RAM     uint64 // sum of workload memory limits
	Swap    uint64 // sum of workload swap allowances
}

// Derive computes the budget of h.
func Derive(h Host, o Overrides) Budget {
	reserve := pct(h.RAM, ReservePercent)
	lo := min(h.RAM/4, ReserveFloor)
	reserve = min(max(reserve, lo), h.RAM/4)
	if o.Reserve > 0 {
		reserve = min(o.Reserve, h.RAM)
	}
	b := Budget{Reserve: reserve, RAM: h.RAM - reserve, Swap: pct(h.Swap, SwapBudgetPct)}
	if o.RAM > 0 {
		b.RAM = min(b.RAM, o.RAM)
	}
	if o.Swap > 0 {
		b.Swap = min(o.Swap, h.Swap)
	}
	return b
}

// Soft is one workload's limits below the hard memory limit the API sets.
type Soft struct {
	High     uint64 // memory.high: the kernel throttles and reclaims here
	Swap     uint64 // the swap allowance W (memory.swap.max)
	SwapHigh uint64 // memory.swap.high (kernel 5.8 and later); 0: none
}

// Allowance is the swap one workload with memory limit may use on a node
// whose swap budget is budget: a quarter of the limit, within the budget.
func Allowance(limit, budget uint64) uint64 {
	return min(pct(limit, WorkloadSwapPct), budget)
}

// For returns the soft limits of a workload with a memory limit. A limit of
// 0 (none) has none. memory.high sits below the limit; the swap allowance is a
// share of the reservation (0 = the limit), the same number the planner counts
// against the node's swap budget.
func For(limit, reservation uint64, b Budget) Soft {
	if limit == 0 {
		return Soft{}
	}
	if reservation == 0 || reservation > limit {
		reservation = limit
	}
	s := Soft{High: limit - limit/highDivisor, Swap: Allowance(reservation, b.Swap)}
	if s.Swap >= swapHighDivisor {
		s.SwapHigh = s.Swap - s.Swap/swapHighDivisor
	}
	return s
}

// pct is x*p/100 without overflow.
func pct(x, p uint64) uint64 { return x/100*p + x%100*p/100 }
