// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster"
)

// nodeJob is one kind of node-side job (raft compaction, tunnel reconnect,
// image cache prune, deploy image resolution): at most one run of a kind is
// in flight on this node, and every run is tracked by the runtime's
// WaitGroup so Close waits for it. The job's own code only decides what to
// run; this owns the busy flag and the goroutine.
type nodeJob struct {
	mu   sync.Mutex
	busy bool
}

// nodeJobKind is a job kind the member loop starts from committed state.
type nodeJobKind struct {
	name string
	job  *nodeJob
	// pending lists the operations this node should run now, in order.
	pending func(v cluster.View) []string
	// run does one operation, its reports included.
	run func(op string)
}

// nodeJobKinds are the kinds startJobs drives. They are built per call so a
// Runtime literal (tests) needs no setup.
func (r *Runtime) nodeJobKinds() []nodeJobKind {
	return []nodeJobKind{
		{name: "image cache", job: &r.imageCacheJob, pending: r.pendingImageCache, run: r.runImageCache},
		{name: "tunnel reconnects", job: &r.tunnelJob, pending: r.pendingTunnelReconnects, run: r.runTunnelReconnect},
		{name: "compactions", job: &r.compactJob, pending: r.pendingCompactions, run: r.runCompaction},
	}
}

// startJobs starts, for each job kind that is not already running, the
// first operation v says this node should run.
func (r *Runtime) startJobs(v cluster.View) (pending bool) {
	for _, kind := range r.nodeJobKinds() {
		if r.holdsOff("job:" + kind.name) {
			continue
		}
		if ops := kind.pending(v); len(ops) > 0 {
			pending = true
			r.startJob(kind.job, ops[0], kind.run)
		}
	}
	return pending
}

// advanceNodeJobs starts the pending jobs of view. It reports whether any
// job is pending, so the member loop follows it.
func (r *Runtime) advanceNodeJobs(ctx context.Context, v cluster.View) bool {
	if r.reports == nil || ctx.Err() != nil {
		return false
	}
	return r.startJobs(v)
}

// startJob runs run(op) in the background unless a run of j is already in
// flight or the runtime is stopping. It reports whether a run started.
func (r *Runtime) startJob(j *nodeJob, op string, run func(op string)) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.busy || r.ctx.Err() != nil {
		return false
	}
	j.busy = true
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() { j.mu.Lock(); j.busy = false; j.mu.Unlock() }()
		run(op)
	}()
	return true
}
