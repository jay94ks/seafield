// SPDX-License-Identifier: Apache-2.0

package app

import (
	"math"
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func TestGoMemoryLimitFollowsTheAppliedBound(t *testing.T) {
	t.Setenv("GOMEMLIMIT", "")
	before := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(before) })

	const high = 726 << 20
	if got := syncGoMemoryLimit(high, true); got != high/2 || debug.SetMemoryLimit(-1) != high/2 {
		t.Fatal("applied bound", got, debug.SetMemoryLimit(-1))
	}
	// A changed memory.daemons moves the limit.
	if got := syncGoMemoryLimit(512<<20, true); got != 256<<20 || debug.SetMemoryLimit(-1) != 256<<20 {
		t.Fatal("changed bound", got)
	}
	// A small bound keeps the floor, even above memory.high.
	if got := syncGoMemoryLimit(128<<20, true); got != 256<<20 || debug.SetMemoryLimit(-1) != 256<<20 {
		t.Fatal("floor", got)
	}
	if got := syncGoMemoryLimit(high, false); got != 0 || debug.SetMemoryLimit(-1) != math.MaxInt64 {
		t.Fatal("bound not applied", got, debug.SetMemoryLimit(-1))
	}
	t.Setenv("GOMEMLIMIT", "1GiB")
	debug.SetMemoryLimit(1 << 30)
	if got := syncGoMemoryLimit(high, true); got != 0 || debug.SetMemoryLimit(-1) != 1<<30 {
		t.Fatal("the operator's GOMEMLIMIT was replaced", got)
	}
}

// A live heap above the soft limit must not stall allocation: the runtime
// bounds the collector's CPU and lets the heap grow.
func TestHeapAboveTheGoMemoryLimitStillAllocates(t *testing.T) {
	t.Setenv("GOMEMLIMIT", "")
	before := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(before) })

	live := make([][]byte, 320)
	for i := range live {
		live[i] = make([]byte, 1<<20)
	}
	syncGoMemoryLimit(16<<20, true)
	start := time.Now()
	for i := range 4096 {
		live[i%len(live)] = make([]byte, 1<<20)
	}
	if took := time.Since(start); took > time.Minute {
		t.Fatal("allocating 4 GiB above the limit took", took)
	} else {
		t.Log("4 GiB above the limit in", took)
	}
	runtime.KeepAlive(live)
}
