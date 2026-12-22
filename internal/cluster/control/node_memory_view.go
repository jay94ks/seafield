// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/workload/membudget"
)

// NodeMemoryView is a node's workload memory budget as the planner and the
// node apply it, for `sfcli node quota show`. It is computed from the
// committed hardware row with membudget.Derive and membudget.Merge, the same
// calls the planner makes (Policy.PlanningContext), never a second formula.
// Read only; never stored.
type NodeMemoryView struct {
	// Reported is false while the node has committed no hardware row: it has
	// no budget yet and every other field is zero.
	Reported bool
	// RAM and Swap are what the node has.
	RAM, Swap uint64
	// Reserve is the RAM kept for sfcd, sfed and the system; RAMBudget and
	// SwapBudget are the sums the workloads' memory limits and swap
	// allowances may reach.
	Reserve, RAMBudget, SwapBudget uint64
	// Reserved is the memory all tenants' reservations hold on the node
	// (the same sum the planner charges against RAMBudget); SwapReserved is
	// the swap allowance those reservations take.
	Reserved, SwapReserved uint64
	// ReserveSet, RAMSet and SwapSet say an administrator's value is in
	// effect (the node's own setting or the node-wide quota) instead of the
	// derived default.
	ReserveSet, RAMSet, SwapSet bool
}

// AttachMemory fills Memory of every node-wide limit entry of items from the
// committed hardware book and the reservations in r.
func (r Resources) AttachMemory(items []ResourceEntry, book NodeHardwareBook) {
	for i := range items {
		l := items[i].Limit
		if l == nil || l.Tenant != "" {
			continue
		}
		v := &NodeMemoryView{}
		items[i].Memory = v
		host, ok := book.Host(l.Node)
		if !ok {
			continue
		}
		o := membudget.Merge(book.OverridesFor(l.Node, l.Owner), MemoryOverrides(*l))
		b := membudget.Derive(host, o)
		v.Reported, v.RAM, v.Swap = true, host.RAM, host.Swap
		v.Reserve, v.RAMBudget, v.SwapBudget = b.Reserve, b.RAM, b.Swap
		v.ReserveSet, v.RAMSet, v.SwapSet = o.Reserve > 0, o.RAM > 0, o.Swap > 0
		if used, err := r.Quotas.Usage("", l.Node); err == nil {
			v.Reserved = used.Memory
		}
		for _, res := range r.Quotas.Reservations() {
			if res.Node == l.Node {
				v.SwapReserved += membudget.Allowance(res.Need.Memory, b.Swap)
			}
		}
	}
}
