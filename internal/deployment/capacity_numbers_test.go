// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"testing"
)

// A memory capacity refusal says how much the service needs and what the tenant
// has left on the node: counts only.
func TestNodeCapacityCarriesTheMemoryNumbers(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	nodes := map[string]PlanningNode{}
	for id, n := range ctx.Nodes {
		n.Capacity.Memory = 100 << 20 // under the fixture's limits
		nodes[id] = n
	}
	ctx.Nodes = nodes
	_, err := Compile(smallCompose(t), f.c, ctx)
	var in *InputError
	if !errors.As(err, &in) || in.Code != "NODE_CAPACITY" {
		t.Fatal("not a capacity refusal", err)
	}
	if in.Needed == 0 || in.Needed <= in.Free || in.Free > 100<<20 {
		t.Fatalf("needed %d, free %d: the numbers do not say what is short", in.Needed, in.Free)
	}
}

// One sentence for every client: which resource is short, in its own unit, and
// exact counts when the rounded texts would read the same.
func TestShortageText(t *testing.T) {
	cases := []struct {
		s    Shortage
		want string
	}{
		{Shortage{CapacityMemory, 256 << 20, 100 << 20}, "the service needs 256.0 MiB of memory and this tenant has 100.0 MiB left on the node"},
		{Shortage{CapacitySwap, 64 << 20, 16 << 20}, "the service needs 64.0 MiB of swap allowance and this tenant has 16.0 MiB left on the node"},
		{Shortage{CapacityCPU, 2e9, 5e8}, "the service needs 2.00 CPUs and this tenant has 0.50 CPUs left on the node"},
		{Shortage{CapacityMemory, 256<<20 + 100, 256<<20 - 100}, "the service needs 268435556 bytes of memory and this tenant has 268435356 bytes left on the node"},
		{Shortage{CapacityCPU, 1000000001, 1000000000}, "the service needs 1000000001 nano-CPUs and this tenant has 1000000000 nano-CPUs left on the node"},
	}
	for _, c := range cases {
		if got := c.s.Text(); got != c.want {
			t.Fatalf("%v:\n got %q\nwant %q", c.s, got, c.want)
		}
	}
}

// CPU being the short resource says so, in CPUs; memory fitting is not blamed.
func TestNodeCapacityNamesCPU(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	nodes := map[string]PlanningNode{}
	for id, n := range ctx.Nodes {
		n.Capacity.CPU = 1 // nano-CPUs: nothing fits
		nodes[id] = n
	}
	ctx.Nodes = nodes
	_, err := Compile(smallCompose(t), f.c, ctx)
	var in *InputError
	if !errors.As(err, &in) || in.Code != "NODE_CAPACITY" || in.Resource != CapacityCPU || in.Needed <= in.Free {
		t.Fatalf("not a CPU shortage: %+v %v", in, err)
	}
}

// A used-up swap budget is a swap shortage, not a bare capacity refusal.
func TestNodeCapacityNamesSwap(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	nodes := map[string]PlanningNode{}
	for id, n := range ctx.Nodes {
		n.SwapBudget, n.SwapUsed = 100<<20, 100<<20
		nodes[id] = n
	}
	ctx.Nodes = nodes
	_, err := Compile(smallCompose(t), f.c, ctx)
	var in *InputError
	if !errors.As(err, &in) || in.Code != "NODE_CAPACITY" || in.Resource != CapacitySwap || in.Needed == 0 || in.Free != 0 {
		t.Fatalf("not a swap shortage: %+v %v", in, err)
	}
}
