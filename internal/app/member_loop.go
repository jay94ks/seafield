// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/wait"
)

// memberFollow is how soon a member-loop step looks again while it has
// work in flight whose next deadline it does not know. Progress there is not always a committed object change
// (a learner catching up, a write fence ending, a background job that failed
// without a report), so a pending step keeps a short deadline; an idle one
// waits for a reason (devel/design/event-wait.md W-d).
const memberFollow = time.Second

// memberRetryMax caps the wait after a member step fails again and again.
const memberRetryMax = 30 * time.Second

// memberRetry is the wait after the n-th failure in a row: memberFollow,
// doubled each time, at most memberRetryMax.
func memberRetry(n int) time.Duration {
	d := memberFollow
	for i := 1; i < n && d < memberRetryMax; i++ {
		d *= 2
	}
	return min(d, memberRetryMax)
}

// memberDrift is the fallback of a member-loop step with nothing pending:
// the same level as the module loop's drift.
const memberDrift = moduleDrift

// vaultUpkeepDrift keeps builtin vault upkeep at its own 30 s cadence.
const vaultUpkeepDrift = 30 * time.Second

// memberPass is the one committed view and member directory a pass of the
// member loop reads (tech lead 2026-11-30: decode Members once per pass and
// pass it to the steps). Only the loop goroutine uses it; AfterPass drops it.
// Steps only read the directory.
type memberPass struct {
	mu   sync.Mutex
	ok   bool
	view cluster.View
	d    membership.Directory
}

func (p *memberPass) get(ctx context.Context, r *Runtime) (cluster.View, membership.Directory, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ok {
		return p.view, p.d, nil
	}
	view, d, err := r.members(ctx, false)
	if err != nil {
		return view, d, err
	}
	p.ok, p.view, p.d = true, view, d
	return view, d, nil
}

func (p *memberPass) drop() {
	p.mu.Lock()
	p.ok, p.view, p.d = false, cluster.View{}, membership.Directory{}
	p.mu.Unlock()
}

// follow is a step result that looks again soon while pending.
func follow(pending bool) wait.Result {
	if pending {
		return wait.Result{Next: time.Now().Add(memberFollow)}
	}
	return wait.Result{}
}

// memberLoop runs the member steps on committed object changes, Raft
// configuration changes, leader and contact changes, and their own deadlines, instead of a 500ms ticker.
func (r *Runtime) memberLoop() {
	defer r.wg.Done()
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	go func() {
		select {
		case <-r.identityRestart:
			cancel()
		case <-ctx.Done():
		}
	}()
	loop := r.memberStepLoop()
	r.addWaitLoop(loop)
	loop.Run(ctx)
}

func (r *Runtime) memberStepLoop() *wait.Loop {
	pass := &memberPass{}
	type memberStep struct {
		name  string
		drift time.Duration
		// leaderOnly steps are skipped, with no MinGap hold, while this node
		// is not the leader: a pass run as a candidate must not delay the
		// first pass as leader (a fresh cluster lists its first node then).
		leaderOnly bool
		run        func(ctx context.Context, view cluster.View, d membership.Directory) (wait.Result, error)
	}
	steps := []memberStep{
		{name: "identity-rotation", run: func(ctx context.Context, view cluster.View, d membership.Directory) (wait.Result, error) {
			err := r.advanceIdentityRotation(ctx, view, d)
			if err != nil {
				r.recordIdentityFailure(ctx)
			}
			pending := false
			if r.installation != nil {
				for _, row := range d.Rotations {
					pending = pending || row.Node == r.installation.record.Root.Self.ID && !row.Settled()
				}
			}
			return follow(pending), err
		}},
		{name: "seal-key", run: func(ctx context.Context, view cluster.View, d membership.Directory) (wait.Result, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return wait.Result{}, r.advanceSealKey(ctx, view, d)
		}},
		{name: "node-jobs", run: func(ctx context.Context, view cluster.View, _ membership.Directory) (wait.Result, error) {
			return follow(r.advanceNodeJobs(ctx, view)), nil
		}},
		{name: "registry-maintenance", run: func(ctx context.Context, view cluster.View, _ membership.Directory) (wait.Result, error) {
			return follow(r.advanceRegistryMaintenance(ctx, view)), nil
		}},
		{name: "compaction-skips", run: func(ctx context.Context, view cluster.View, _ membership.Directory) (wait.Result, error) {
			return follow(r.skipUnreachableCompactions(ctx, view)), nil
		}},
		{name: "certificate-master", run: func(ctx context.Context, view cluster.View, d membership.Directory) (wait.Result, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return wait.Result{}, r.advanceCertificateMaster(ctx, view, d)
		}},
		{name: "builtin-vault", drift: vaultUpkeepDrift, run: func(ctx context.Context, _ cluster.View, _ membership.Directory) (wait.Result, error) {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			r.advanceBuiltinVault(ctx)
			r.upkeepDataKeys(ctx)
			return wait.Result{}, nil
		}},
		{name: "leader-members", leaderOnly: true, run: func(ctx context.Context, view cluster.View, d membership.Directory) (wait.Result, error) {
			if !r.Engine().IsLeader() {
				return wait.Result{}, nil
			}
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			pending, err := r.advanceLeaderMembers(ctx, view, d)
			return follow(pending), err
		}},
	}
	loop := &wait.Loop{Name: "members", Hub: r.waits, AfterPass: pass.drop}
	on := []wait.Source{wait.On(wait.Wake, wakeRaftObjects, wakeRaftConfiguration), wait.On(wait.Leader), wait.On(wait.Contact)}
	for _, s := range steps {
		s := s
		// failures counts this step's errors in a row: the next look is
		// memberFollow doubled per failure up to memberRetryMax, and back to
		// memberFollow after a success (tech lead 2026-11-30).
		failures := 0
		drift := s.drift
		if drift == 0 {
			drift = memberDrift
		}
		var when func() bool
		if s.leaderOnly {
			// Leader with replay at its durable checkpoint: before that the
			// configuration cannot be read (ErrRecovering), and a failed run
			// would hold the step for MinGap past the moment replay is ready.
			// Readiness rotates the engine's change signal, which
			// bookWakeLoop turns into the raft-configuration wake.
			when = func() bool {
				e := r.Engine()
				if e == nil || !e.IsLeader() {
					return false
				}
				_, ready := e.PublishedConfigurationMark()
				return ready
			}
		}
		loop.Steps = append(loop.Steps, wait.Step{Name: s.name, On: on, Drift: drift, When: when, Run: func(ctx context.Context) (res wait.Result, err error) {
			select {
			case <-r.identityRestart:
				return wait.Result{}, nil
			default:
			}
			view, d, err := pass.get(ctx, r)
			if err == nil {
				timedMemberStep(s.name, func() { res, err = s.run(ctx, view, d) })
			}
			r.problems.observe(logsub.Members, "members", s.name, err)
			if err != nil {
				// The old 500ms loop retried a failing step on its next tick.
				// Here a failing step looks again after memberFollow, then
				// backs off: a join or a configuration publish that fails only
				// while Raft is still recovering is retried soon, and a step
				// that keeps failing does not spin. Wakes still run it sooner.
				failures++
				return wait.Result{Next: time.Now().Add(memberRetry(failures))}, nil
			}
			failures = 0
			return res, nil
		}})
	}
	return loop
}

// advanceLeaderMembers is the leader's member work on the pass view: drains,
// member jobs, aborted joins, the Raft configuration and removals. It
// reports whether anything is still in flight, and the configuration
// sync's error.
func (r *Runtime) advanceLeaderMembers(ctx context.Context, view cluster.View, d membership.Directory) (bool, error) {
	// A drain moves on as its volume moves commit, which wakes the loop; it
	// has no deadline of its own, so it is not followed.
	r.advanceNodeDrains(ctx, view, d)
	pending := false
	for _, entry := range d.Entries {
		if entry.Job.Pending != nil && (entry.Phase == membership.Promoting || entry.Phase == membership.Demoting || entry.Phase == membership.Moving || entry.Job.Pending.Phase != reconcile.Prepared) {
			pending = true
			_ = r.advanceMember(ctx, entry.Peer.ID, false)
		}
		if ctx.Err() != nil {
			return true, nil
		}
	}
	for _, entry := range d.Entries {
		if entry.Abort != nil && ctx.Err() == nil {
			pending = true
			if err := r.advanceAbortJoin(ctx, entry.Peer.ID); err != nil {
				logsub.Warnf(logsub.Members, "membership: abort join of %s: %v", entry.Peer.ID, err)
			}
		}
	}
	var syncErr error
	if ctx.Err() == nil {
		syncErr = r.syncMemberConfiguration(ctx, view, d)
	}
	// Refresh after join/configuration reports; a removal always consumes
	// the current original job and the actually installed voting prefix.
	// With no committed change since the pass view, that is d itself.
	if ctx.Err() == nil {
		current, readErr := d, error(nil)
		if now, err := r.Engine().Read(ctx, false); err != nil || now.State.ObjectsID() != view.State.ObjectsID() {
			_, current, readErr = r.members(ctx, false)
		}
		if readErr == nil && current.Runtime != nil {
			for _, operation := range current.Runtime.Operations {
				if operation.Job.Pending != nil {
					pending = true
					_ = r.advanceNodeRemoval(ctx, operation.ID)
				}
				if ctx.Err() != nil || !r.Engine().IsLeader() {
					break
				}
			}
		}
	}
	return pending, syncErr
}
