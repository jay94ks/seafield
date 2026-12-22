// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/workload/membudget"
)

func TestBudgetCapacityNeverBelowUsed(t *testing.T) {
	b := membudget.Budget{RAM: 6 << 30}
	if got := budgetCapacity(8<<30, 1<<30, b); got != 6<<30 {
		t.Fatal(got)
	}
	// A node already over the budget keeps its reservations and takes no more.
	if got := budgetCapacity(8<<30, 7<<30, b); got != 7<<30 {
		t.Fatal(got)
	}
	// A smaller quota capacity stays.
	if got := budgetCapacity(2<<30, 1<<30, b); got != 2<<30 {
		t.Fatal(got)
	}
}

// The node counts what the planner counts: the reservation, the spec's when the
// engine zeroed it, else the limit; never more than the limit.
func TestUsedMemoryIsTheReservation(t *testing.T) {
	for _, c := range []struct{ limit, held, spec, want int64 }{
		{128 << 20, 0, 0, 128 << 20},              // no reservation: the limit, as before
		{128 << 20, 32 << 20, 32 << 20, 32 << 20}, // the engine holds it
		{128 << 20, 0, 32 << 20, 32 << 20},        // the engine zeroed it: the spec's, not the limit
		{128 << 20, 256 << 20, 0, 128 << 20},      // never above the limit
		{0, 32 << 20, 32 << 20, 32 << 20},         // reservation without a limit
	} {
		if got := usedMemory(c.limit, c.held, c.spec); got != c.want {
			t.Fatalf("usedMemory(%d, %d, %d) = %d, want %d", c.limit, c.held, c.spec, got, c.want)
		}
	}
}
