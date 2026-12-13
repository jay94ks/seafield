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
