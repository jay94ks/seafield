// SPDX-License-Identifier: Apache-2.0

package app

import "time"

// nodeMemoryEvery is how often the two slices' bounds are written again: the
// workloads slice appears with the first container, and systemd resets both
// when it reloads the units.
var nodeMemoryEvery = 30 * time.Second

// nodeMemoryLoop keeps memory.high of the daemons slice (node.yaml
// memory.daemons) and of the workloads slice (the node's workload budget).
func (r *Runtime) nodeMemoryLoop() {
	r.goLoop("node-memory", nodeMemoryEvery, nil, loopRunFirst, func() {
		r.syncDaemonMemory()
		// sfc.slice protects its children as far as it holds their sum:
		// written last, from what both children hold now.
		defer r.noteParentLow()
		if b, ok := r.memoryBudget(); ok {
			r.noteSliceBudget(b)
		}
	})
}
