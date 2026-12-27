// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/workload"
)

// DaemonMemory is the memory bound of the node daemons' slice and what the
// slice uses now, for `sfcli node diagnostics`.
type DaemonMemory struct {
	// High is the effective memory.high in bytes and Source says where it
	// comes from: "node.yaml memory.daemons" or "default 10% of RAM".
	High   uint64
	Source string
	// Applied: the slice exists and holds High. False before systemd made the
	// slice (older units) or without cgroup v2.
	Applied bool
	// Current is the slice's memory (anon plus file plus kernel), Anon its
	// anonymous part and File its page cache, mapped files included.
	Current, Anon, File uint64
	// Low is the memory.low of the slice and its parent in bytes, 0 when it
	// is not applied; LowReason says why it is not.
	Low       uint64
	LowReason string
}

// syncDaemonMemory sets the daemon slice's memory.high from node.yaml
// memory.daemons (default 10% of the node's RAM) and remembers what the slice
// uses. Best effort, checked again by nodeMemoryLoop: the file is only rewritten
// when it changed.
func (r *Runtime) syncDaemonMemory() {
	h, ok := hostMemory()
	if !ok || r.installation == nil {
		return
	}
	high, set, err := r.installation.config.Memory.DaemonsBytes(h.RAM)
	if err != nil {
		return // refused when node.yaml was loaded
	}
	m := DaemonMemory{High: high, Source: "default 10% of RAM"}
	if set {
		m.Source = "node.yaml memory.daemons"
	}
	m.Applied, m.Current, m.Anon, m.File = applyDaemonSlice(high)
	if m.Applied {
		m.Low, m.LowReason = applyDaemonLow(high)
	} else {
		m.LowReason = "memory.high is not applied"
	}
	previous := r.daemonMemory.Swap(&m)
	if line := daemonMemoryNote(previous, m); line != "" {
		if m.Applied {
			logsub.Infof(logsub.Diag, "%s", line)
		} else {
			logsub.Warnf(logsub.Diag, "%s", line)
		}
	}
}

// daemonMemoryNote is the log line of a bound that was set, changed or could
// not be set, empty while nothing changed since the previous sync.
func daemonMemoryNote(previous *DaemonMemory, m DaemonMemory) string {
	if previous != nil && previous.Applied == m.Applied && previous.High == m.High && previous.Low == m.Low && previous.LowReason == m.LowReason {
		return ""
	}
	if !m.Applied {
		return fmt.Sprintf("memory bound of sfcd and sfed not applied: %s is missing or memory.high cannot be written (wanted %d bytes, %s)", workload.SliceDir(workload.DaemonsSlice), m.High, m.Source)
	}
	if m.Low == 0 {
		return fmt.Sprintf("memory bound of sfcd and sfed: %d bytes (%s), in use %d; protected memory not applied: %s", m.High, m.Source, m.Current, m.LowReason)
	}
	return fmt.Sprintf("memory bound of sfcd and sfed: %d bytes (%s), protected below %d, in use %d", m.High, m.Source, m.Low, m.Current)
}

// daemonMemoryStatus is the last synced status, or nil before the first.
func (r *Runtime) daemonMemoryStatus() *DaemonMemory { return r.daemonMemory.Load() }

// noteParentLow keeps sfc.slice's memory.low at the sum of its children's and
// logs, once per change, when it cannot.
func (r *Runtime) noteParentLow() {
	if _, reason := syncParentLow(); reason != "" {
		logsub.Changed(logsub.Diag, "parent-low", "%s", reason)
		return
	}
	logsub.ClearChanged(logsub.Diag, "parent-low")
}
