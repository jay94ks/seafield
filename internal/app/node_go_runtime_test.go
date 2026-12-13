// SPDX-License-Identifier: Apache-2.0

package app

import "testing"

func TestReadGoRuntimeReportsTheHeap(t *testing.T) {
	g := readGoRuntime()
	if g.Total == 0 || g.HeapObjects == 0 || g.HeapGoal == 0 || g.GOGC == 0 {
		t.Fatalf("empty runtime read: %+v", g)
	}
	if g.HeapObjects+g.HeapFree+g.HeapReleased+g.HeapUnused > g.Total {
		t.Fatalf("heap classes exceed the total: %+v", g)
	}
}
