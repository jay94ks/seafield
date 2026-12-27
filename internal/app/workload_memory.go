// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/membudget"
)

// memoryBudget is this node's workload memory budget when the cluster has
// the workload-memory-budget feature and the host's memory is known.
func (r *Runtime) memoryBudget() (membudget.Budget, bool) {
	if !r.Engine().ClusterFeatures().Has(buildinfo.AppWorkloadMemoryBudgetV1) {
		return membudget.Budget{}, false
	}
	h, over, _, ok := r.memoryInputs()
	if !ok {
		return membudget.Budget{}, false
	}
	return membudget.Derive(h, over), true
}

// memoryInputs are the host and the overrides in force: the node's own
// (its committed hardware row, so they are the values the planner budgets
// with) merged with the node quota's by membudget.Merge. swapSource names where
// the swap budget comes from.
func (r *Runtime) memoryInputs() (h membudget.Host, over membudget.Overrides, swapSource string, ok bool) {
	h, ok = hostMemory()
	if !ok {
		return
	}
	var node, quota membudget.Overrides
	if v, err := r.Engine().Read(r.ctx, false); err == nil {
		if r.Engine().ClusterFeatures().Has(buildinfo.AppNodeMemoryOverridesV1) {
			if book, err := r.controlPolicy.NodeHardwareBook(v.State); err == nil {
				node = book.OverridesFor(r.rootNode, r.commandIdentity().Public)
			}
		}
		if res, err := r.controlPolicy.Resources(v.State); err == nil {
			if limit, found := res.Quotas.Limit("", r.rootNode); found {
				quota = control.MemoryOverrides(limit)
			}
		}
	}
	over = membudget.Merge(node, quota)
	swapSource = "default 50% of swap"
	switch {
	case quota.Swap > 0 && (node.Swap == 0 || quota.Swap <= node.Swap):
		swapSource = "node quota swap"
	case node.Swap > 0:
		swapSource = "node.yaml memory.workloadSwap"
	}
	return
}

// nodeMemoryOverrides are node.yaml memory.reserve and memory.workloadSwap
// for a host (zero: derive), as the node reports them; the budget uses the
// committed row (memoryInputs). node.yaml was validated when it was loaded.
func (r *Runtime) nodeMemoryOverrides(h membudget.Host) membudget.Overrides {
	var o membudget.Overrides
	if r.installation == nil {
		return o
	}
	if v, ok, err := r.installation.config.Memory.ReserveBytes(h.RAM); err == nil && ok {
		o.Reserve = v
	}
	if v, ok := r.nodeSwapBudget(h); ok {
		o.Swap = v
	}
	return o
}

// committedNodeOverrides are the node's overrides in its committed hardware
// row.
func (r *Runtime) committedNodeOverrides() (membudget.Overrides, bool) {
	v, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		return membudget.Overrides{}, false
	}
	book, err := r.controlPolicy.NodeHardwareBook(v.State)
	if err != nil {
		return membudget.Overrides{}, false
	}
	row, ok := book.Row(r.rootNode)
	if !ok || row.Owner != r.commandIdentity().Public {
		return membudget.Overrides{}, false
	}
	return row.Overrides(), true
}

// nodeSwapBudget is memory.workloadSwap in bytes when node.yaml sets it.
func (r *Runtime) nodeSwapBudget(h membudget.Host) (uint64, bool) {
	if r.installation == nil {
		return 0, false
	}
	v, ok, err := r.installation.config.Memory.WorkloadSwapBytes(h.Swap)
	return v, ok && err == nil
}

// WorkloadMemory is the node's workload memory budget as `sfcli node
// diagnostics` shows it. Enabled is false while the cluster lacks the
// workload-memory-budget feature (the numbers are then what it would use).
type WorkloadMemory struct {
	Enabled          bool
	RAM, Swap        uint64 // the host
	Reserve          uint64
	ReserveSource    string
	BudgetRAM        uint64
	BudgetSwap       uint64
	BudgetSwapSource string
	// Pending: node.yaml sets reserve or workloadSwap values the cluster has
	// not committed yet (or lacks the node-memory-overrides feature), so the
	// node and the planner still use the committed ones.
	Pending bool
}

// workloadMemoryStatus is the effective budget, nil when the host's memory
// is unknown.
func (r *Runtime) workloadMemoryStatus() *WorkloadMemory {
	if r.installation == nil {
		return nil
	}
	h, over, swapSource, ok := r.memoryInputs()
	if !ok {
		return nil
	}
	b := membudget.Derive(h, over)
	m := &WorkloadMemory{Enabled: r.Engine().ClusterFeatures().Has(buildinfo.AppWorkloadMemoryBudgetV1), RAM: h.RAM, Swap: h.Swap,
		Reserve: b.Reserve, ReserveSource: "default 12% of RAM", BudgetRAM: b.RAM, BudgetSwap: b.Swap, BudgetSwapSource: swapSource}
	if over.Reserve > 0 {
		m.ReserveSource = "node.yaml memory.reserve"
	}
	local := r.nodeMemoryOverrides(h)
	committed := r.Engine().ClusterFeatures().Has(buildinfo.AppNodeMemoryOverridesV1)
	if node, ok := r.committedNodeOverrides(); ok && committed {
		m.Pending = node.Reserve != local.Reserve || node.Swap != local.Swap
	} else {
		m.Pending = local.Reserve != 0 || local.Swap != 0
	}
	return m
}

// noteSliceBudget sets the workloads slice's budget and logs once when it was
// set, changed or could not be set.
func (r *Runtime) noteSliceBudget(b membudget.Budget) {
	found, err := writeSliceBudget(b)
	line := sliceBudgetNote(found, err, b)
	if last := r.sliceBudget.Swap(&line); line == "" || last != nil && *last == line {
		return
	}
	if err != nil {
		logsub.Warnf(logsub.Engine, "%s", line)
		return
	}
	logsub.Infof(logsub.Engine, "%s", line)
}

// sliceBudgetNote is the log line of the slice's state, empty while the slice
// does not exist: a node without containers has none.
func sliceBudgetNote(found bool, err error, b membudget.Budget) string {
	switch {
	case err != nil:
		return fmt.Sprintf("memory budget of the workloads not applied to %s: %v", workload.SliceDir(workload.WorkloadsSlice), err)
	case !found:
		return ""
	}
	return fmt.Sprintf("memory budget of the workloads: memory.high %d, memory.swap.high %d bytes", b.RAM, b.Swap)
}

// softMemoryLimits is the soft limits of a new container with memory limit.
func (r *Runtime) softMemoryLimits(limit uint64) (membudget.Soft, bool) {
	b, ok := r.memoryBudget()
	if !ok {
		return membudget.Soft{}, false
	}
	return membudget.For(limit, b), true
}

// budgetCapacity is the memory capacity a node reports: what workloads may
// reserve under the budget, but never below what they already reserve, so a
// node that was already over it keeps running and only takes no new work.
func budgetCapacity(capacity, used uint64, b membudget.Budget) uint64 {
	return max(min(capacity, b.RAM), used)
}

var errHardwareReport = errors.New("node hardware report was not applied")

// reportHardware commits this node's RAM and swap when they differ from what
// the cluster has (once after boot or when they change; R14), so the planner
// can apply the same budget the node does. Only with the feature, and only
// once the first container will use it.
func (r *Runtime) reportHardware(ctx context.Context) {
	if r.historicalOwner || !r.Engine().ClusterFeatures().Has(buildinfo.AppWorkloadMemoryBudgetV1) || r.rootNode == "" {
		return
	}
	host, ok := hostMemory()
	if !ok {
		return
	}
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return
	}
	book, err := r.controlPolicy.NodeHardwareBook(v.State)
	if err != nil {
		return
	}
	var want membudget.Overrides
	if r.Engine().ClusterFeatures().Has(buildinfo.AppNodeMemoryOverridesV1) {
		want = r.nodeMemoryOverrides(host)
	}
	if row, ok := book.Row(r.rootNode); ok && row.Owner == r.commandIdentity().Public && row.RAM == host.RAM && row.Swap == host.Swap && row.Reserve == want.Reserve && row.WorkloadSwap == want.Swap {
		return
	}
	report := control.NodeHardwareReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Node: r.rootNode,
		Epoch: v.State.ModuleEpoch(), RootRevision: v.State.Object(control.NodeHardwareKey).Revision, At: uint64(time.Now().Unix()), RAM: host.RAM, Swap: host.Swap, Reserve: want.Reserve, WorkloadSwap: want.Swap}
	report.Signature = r.sign(control.NodeHardwareReportBytes(report))
	if r.Engine().IsLeader() {
		command, err := report.Command()
		if err == nil {
			_, _ = r.Engine().Submit(ctx, command)
		}
		return
	}
	_, _ = r.report(ctx, "node-hardware-report", report, errHardwareReport)
}

// softMemoryView is what the last soft memory sync found, for diagnostics.
type softMemoryView struct {
	mu        sync.Mutex
	outside   []string
	swapAbove []string
	logged    map[string]string
}

// OutsideWorkloadSlice names the running workloads that sit outside
// sfc-workloads.slice (made before the feature). Empty without the feature.
func (r *Runtime) outsideWorkloadSlice() []string {
	r.softMemory.mu.Lock()
	defer r.softMemory.mu.Unlock()
	return slices.Clone(r.softMemory.outside)
}

// swapAboveAllowance names the running workloads whose swap bound is above
// their allowance; a redeploy lowers it (never lowered in place).
func (r *Runtime) swapAboveAllowance() []string {
	r.softMemory.mu.Lock()
	defer r.softMemory.mu.Unlock()
	return slices.Clone(r.softMemory.swapAbove)
}

// syncSoftMemory brings the containers this node runs to the soft limits of
// their memory limit in place; one that fails keeps running and is logged
// once per reason.
func (r *Runtime) syncSoftMemory(ctx context.Context) {
	if r.workload == nil || !r.Engine().ClusterFeatures().Has(buildinfo.AppWorkloadMemoryBudgetV1) {
		r.softMemory.mu.Lock()
		r.softMemory.outside, r.softMemory.swapAbove = nil, nil
		r.softMemory.mu.Unlock()
		return
	}
	rep, err := r.workload.SyncSoftMemory(ctx, r.owner)
	if err != nil {
		return
	}
	r.softMemory.mu.Lock()
	defer r.softMemory.mu.Unlock()
	r.softMemory.outside, r.softMemory.swapAbove = rep.Outside, rep.SwapAboveAllowance
	if r.softMemory.logged == nil {
		r.softMemory.logged = map[string]string{}
	}
	for name, why := range rep.Failed {
		if r.softMemory.logged[name] != why {
			r.softMemory.logged[name] = why
			logsub.Warnf(logsub.Engine, "workload memory: %s keeps its limits, soft limits not applied: %s", name, why)
		}
	}
	for name := range r.softMemory.logged {
		if _, still := rep.Failed[name]; !still {
			delete(r.softMemory.logged, name)
		}
	}
}

// setObjectsMemoBudget lets the memoized whole-state maps hold at most 1/64
// of this node's RAM (8 MiB to 256 MiB): 32 MiB on a 2 GB node.
func setObjectsMemoBudget() {
	budget := uint64(32 << 20)
	if h, ok := hostMemory(); ok {
		budget = min(max(h.RAM/64, 8<<20), 256<<20)
	}
	state.SetObjectsMemoBudget(budget)
}
