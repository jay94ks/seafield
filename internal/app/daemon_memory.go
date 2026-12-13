// SPDX-License-Identifier: Apache-2.0

package app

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
}

// syncDaemonMemory sets the daemon slice's memory.high from node.yaml
// memory.daemons (default 10% of the node's RAM) and remembers what the slice
// uses. Best effort, written again every report: the file is only rewritten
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
	r.daemonMemory.Store(&m)
}

// daemonMemoryStatus is the last synced status, or nil before the first.
func (r *Runtime) daemonMemoryStatus() *DaemonMemory { return r.daemonMemory.Load() }
