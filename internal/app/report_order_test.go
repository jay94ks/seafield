// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"slices"
	"testing"
)

func TestReportOrderPutsRefusedItemsLast(t *testing.T) {
	var o reportOrder
	marks := []string{"1", "1", "1"}
	order := func() []int {
		return o.order(3, func(i int) (string, string) { return string(rune('a' + i)), marks[i] })
	}
	check := func(what string, want ...int) {
		t.Helper()
		if got := order(); !slices.Equal(got, want) {
			t.Fatal(what, got)
		}
	}
	check("nothing refused", 0, 1, 2)
	refused := errors.New("refused")
	o.sent("a", "1", refused)
	check("the refused one is last", 1, 2, 0)
	o.sent("b", "1", refused)
	check("the longest waiting one first among the refused", 2, 0, 1)
	o.sent("a", "1", refused)
	check("refused again, it waits behind the other", 2, 1, 0)
	marks[1] = "2"
	check("a new revision is tried in its place", 1, 2, 0)
	o.sent("b", "2", nil)
	o.sent("a", "1", nil)
	check("applied", 0, 1, 2)
}
