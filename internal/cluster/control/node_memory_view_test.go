// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/membudget"
)

func TestTheNodeMemoryViewIsDerivedLikeThePlannerDoes(t *testing.T) {
	q, err := tenancy.NewQuotas([32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	r := Resources{Quotas: q}
	key := [32]byte{9}
	const gib = 1 << 30
	book := NodeHardwareBook{Schema: 1, Nodes: []NodeHardware{{Node: "n1", Owner: key, RAM: 8 * gib, Swap: 4 * gib, At: 1, Reserve: gib}}}

	items := []ResourceEntry{
		{Key: "limit//n1", Limit: &tenancy.NodeLimit{Node: "n1", Owner: key, Default: true}},
		{Key: "limit//n2", Limit: &tenancy.NodeLimit{Node: "n2", Owner: key, Default: true}},
		{Key: "limit/t/n1", Limit: &tenancy.NodeLimit{Tenant: "t", Node: "n1", Owner: key}},
		{Key: "system"},
	}
	r.AttachMemory(items, book)

	// the same two calls the planner makes
	want := membudget.Derive(membudget.Host{RAM: 8 * gib, Swap: 4 * gib}, membudget.Merge(book.OverridesFor("n1", key), MemoryOverrides(*items[0].Limit)))
	m := items[0].Memory
	if m == nil || !m.Reported || m.Reserve != want.Reserve || m.RAMBudget != want.RAM || m.SwapBudget != want.Swap {
		t.Fatalf("n1 = %+v, want budget %+v", m, want)
	}
	if !m.ReserveSet || m.RAMSet || m.SwapSet {
		t.Fatalf("only the node's own reserve is set: %+v", m)
	}
	if m.Reserved != 0 || m.SwapReserved != 0 {
		t.Fatalf("nothing is reserved: %+v", m)
	}

	if n2 := items[1].Memory; n2 == nil || n2.Reported || *n2 != (NodeMemoryView{}) {
		t.Fatalf("a node with no committed hardware says nothing: %+v", n2)
	}
	if items[2].Memory != nil || items[3].Memory != nil {
		t.Fatal("only node-wide limit entries carry a budget")
	}
}

func TestANodeWideQuotaShowsAsTheAdministratorsBudget(t *testing.T) {
	q, _ := tenancy.NewQuotas([32]byte{1})
	r := Resources{Quotas: q}
	key := [32]byte{9}
	const gib = 1 << 30
	book := NodeHardwareBook{Schema: 1, Nodes: []NodeHardware{{Node: "n1", Owner: key, RAM: 16 * gib, Swap: 8 * gib, At: 1}}}
	limit := tenancy.NodeLimit{Node: "n1", Owner: key, Capacity: workload.Resources{CPU: 4e9, Memory: 10 * gib}, Swap: 2 * gib}
	items := []ResourceEntry{{Limit: &limit}}
	r.AttachMemory(items, book)
	m := items[0].Memory
	if m.RAMBudget != 8*gib || m.SwapBudget != 2*gib || !m.RAMSet || !m.SwapSet || m.ReserveSet {
		t.Fatalf("budget = %+v", m)
	}
}
