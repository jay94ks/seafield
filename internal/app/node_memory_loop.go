// SPDX-License-Identifier: Apache-2.0

package app

import (
	"time"

	"github.com/jay94ks/seafield/internal/workload"
)

// nodeMemoryEvery is how often the two slices' bounds are written again: the
// workloads slice appears with the first container, and systemd resets both
// when it reloads the units.
var nodeMemoryEvery = 30 * time.Second

// nodeMemoryLoop keeps memory.high of the daemons slice (node.yaml
// memory.daemons), and memory.high and memory.low of the workloads slice (the
// node's workload budget and the explicit reservations within it).
func (r *Runtime) nodeMemoryLoop() {
	var index, protected uint64
	r.goLoop("node-memory", nodeMemoryEvery, nil, loopRunFirst, func() {
		r.syncDaemonMemory()
		// sfc.slice protects its two children as far as it holds their sum:
		// written last, from what both children hold now.
		defer r.noteParentLow()
		b, ok := r.memoryBudget()
		if !ok {
			return
		}
		// Reservations change only with a commit.
		if v, err := r.Engine().Read(r.ctx, false); err == nil && v.State.Index() != index {
			if g, err := r.policy.Project(v.State); err == nil {
				index, protected = v.State.Index(), protectedMemory(g.Tasks, r.owner)
			}
		}
		r.noteSliceBudget(b, protected)
	})
}

// protectedMemory is the sum of the explicit reservations (mem_reservation)
// of the Tasks placed on owner; a Task without one has none.
func protectedMemory(tasks map[string]workload.ContainerSpec, owner string) uint64 {
	sum := uint64(0)
	for _, t := range tasks {
		if t.Node == owner && !t.Lifecycle.Released() && t.MemoryReservation > 0 {
			sum += uint64(t.MemoryReservation)
		}
	}
	return sum
}
