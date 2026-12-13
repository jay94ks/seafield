// SPDX-License-Identifier: Apache-2.0

package app

import "runtime/metrics"

// GoRuntime is the Go runtime's own account of the process's memory, so a
// gap between the live heap and the resident set shows what holds it:
// HeapFree (idle spans kept), HeapUnused, Stacks, Other, or GC settings.
// Every number is bytes except GOGC (percent) and GCCycles (count).
type GoRuntime struct {
	// Total is every byte the runtime has mapped and not released.
	Total uint64
	// HeapObjects is live plus not yet swept objects.
	HeapObjects uint64
	// HeapFree is idle heap memory still resident, HeapReleased what went
	// back to the OS, HeapUnused the slack inside in-use spans.
	HeapFree, HeapReleased, HeapUnused uint64
	// Stacks is goroutine stacks, OSStacks thread stacks, Other the rest
	// of the runtime's own tables (metadata, profiling, GC structures).
	Stacks, OSStacks, Other uint64
	// HeapGoal is the heap size the next GC aims at; HeapLive what the last
	// GC found live (0 when this Go does not report it).
	HeapGoal, HeapLive uint64
	// GOGC is the GC percent (negative: off), MemoryLimit the soft memory
	// limit (math.MaxInt64: none), GCCycles the cycles run so far.
	GOGC        int64
	MemoryLimit uint64
	GCCycles    uint64
}

var goRuntimeMetrics = []string{
	"/memory/classes/total:bytes",
	"/memory/classes/heap/objects:bytes",
	"/memory/classes/heap/free:bytes",
	"/memory/classes/heap/released:bytes",
	"/memory/classes/heap/unused:bytes",
	"/memory/classes/heap/stacks:bytes",
	"/memory/classes/os-stacks:bytes",
	"/memory/classes/metadata/other:bytes",
	"/memory/classes/profiling/buckets:bytes",
	"/memory/classes/other:bytes",
	"/gc/heap/goal:bytes",
	"/gc/heap/live:bytes",
	"/gc/gogc:percent",
	"/gc/gomemlimit:bytes",
	"/gc/cycles/total:gc-cycles",
}

// readGoRuntime samples runtime/metrics; a metric this Go lacks stays zero.
func readGoRuntime() *GoRuntime {
	samples := make([]metrics.Sample, len(goRuntimeMetrics))
	for i, name := range goRuntimeMetrics {
		samples[i].Name = name
	}
	metrics.Read(samples)
	u := map[string]uint64{}
	var gogc int64
	for _, s := range samples {
		switch s.Value.Kind() {
		case metrics.KindUint64:
			u[s.Name] = s.Value.Uint64()
			if s.Name == "/gc/gogc:percent" {
				gogc = int64(s.Value.Uint64())
			}
		}
	}
	return &GoRuntime{
		Total: u["/memory/classes/total:bytes"], HeapObjects: u["/memory/classes/heap/objects:bytes"],
		HeapFree: u["/memory/classes/heap/free:bytes"], HeapReleased: u["/memory/classes/heap/released:bytes"], HeapUnused: u["/memory/classes/heap/unused:bytes"],
		Stacks: u["/memory/classes/heap/stacks:bytes"], OSStacks: u["/memory/classes/os-stacks:bytes"],
		Other:    u["/memory/classes/metadata/other:bytes"] + u["/memory/classes/profiling/buckets:bytes"] + u["/memory/classes/other:bytes"],
		HeapGoal: u["/gc/heap/goal:bytes"], HeapLive: u["/gc/heap/live:bytes"],
		GOGC: gogc, MemoryLimit: u["/gc/gomemlimit:bytes"], GCCycles: u["/gc/cycles/total:gc-cycles"],
	}
}
