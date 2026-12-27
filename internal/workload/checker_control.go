// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"errors"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/reconcile"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// ControlContainer consumes one durable checker receipt. save must sync the
// same observation row before returning; a failed save prevents SDK dispatch.
// Recovery observes sent requests and never retransmits them.
func (m *Manager) ControlContainer(ctx context.Context, observation checker.Observation, control checker.ContainerControl, allowEffects bool, save func(checker.ContainerControl) error, authorize func(context.Context) error) error {
	if save == nil || control.ValidateFor(observation) != nil {
		return checker.ErrContract
	}
	return m.ControlContainerAction(ctx, control, allowEffects, func(next checker.ContainerControl) error {
		if next.ValidateFor(observation) != nil {
			return checker.ErrContract
		}
		return save(next)
	}, authorize)
}

// ControlContainerAction shares the exact Stop/Start/Volume-fence state machine
// between checker policy and explicit user intent. The caller owns the same
// original durable receipt, authorization and publication; no new supervisor or
// fabricated checker pass/fail is introduced. Recovery observes sent requests.
func (m *Manager) ControlContainerAction(ctx context.Context, control checker.ContainerControl, allowEffects bool, save func(checker.ContainerControl) error, authorize func(context.Context) error) error {
	if m == nil || m.driver == nil || m.driver.Engine == nil || m.driver.Engine.API == nil || ctx == nil || save == nil || control.Validate() != nil || allowEffects && authorize == nil {
		return checker.ErrContract
	}
	if !strings.HasSuffix(m.driver.Engine.Owner, "/"+control.Target.Owner) {
		return engine.ErrOwnership
	}
	m.controlMu.Lock()
	defer m.controlMu.Unlock()
	if control.Terminal() {
		return nil
	}
	persist := func(next checker.ContainerControl) error {
		if err := next.Validate(); err != nil {
			return err
		}
		if err := save(next); err != nil {
			return err
		}
		if next.Phase != control.Phase {
			// A held reason is logged again once the control moves on.
			delete(m.held, sentKey(control))
		}
		control = next
		return nil
	}
	for steps := 0; steps < 4; steps++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		record, err := m.journal.Read(control.Target.TaskKey)
		if err != nil {
			return err
		}
		if control.Phase == checker.ControlStopSent || control.Phase == checker.ControlStartSent {
			_, err := m.driver.Engine.ContainerInspect(ctx, control.Target.NativeID)
			if cerrdefs.IsNotFound(err) {
				next := control
				next.Phase = checker.ControlCanceled
				return persist(next)
			}
			if err != nil {
				return err
			}
		}
		if !record.State.Applied.Present || record.State.Applied.Generation != control.Target.Generation {
			// Retirement may have removed the original while its control reply
			// was unknown. Only positive absence of THAT native settles it.
			_, err := m.driver.Engine.ContainerInspect(ctx, control.Target.NativeID)
			if !cerrdefs.IsNotFound(err) {
				if control.Phase == checker.ControlStartSent || control.Phase == checker.ControlStopSent {
					m.holdSent(control, "settle: the Task's applied generation moved and its container is still there", errors.Join(reconcile.ErrPending, err))
				}
				return errors.Join(reconcile.ErrPending, err)
			}
			next := control
			next.Phase = checker.ControlCanceled
			return persist(next)
		}
		op := reconcile.Operation{Kind: reconcile.Apply, ID: record.State.LastID, Target: record.State.Applied, Phase: reconcile.Dispatched}
		spec, _, err := m.driver.parameters(control.Target.TaskKey, op)
		if err != nil {
			return err
		}
		cancelUnsent := func() error {
			if len(spec.Volumes) == 0 || control.Phase != checker.ControlPrepared && control.Phase != checker.ControlStopped {
				return nil
			}
			lookup := op
			lookup.ID = 0
			refs, err := m.driver.originalVolumes(spec, control.Target.TaskKey, lookup)
			if err != nil {
				return err
			}
			return m.driver.Volumes.CancelExistingStart(refs)
		}
		status, err := m.statusRecord(ctx, control.Target.TaskKey, record, false, false, false)
		if cerrdefs.IsNotFound(err) {
			next := control
			next.Phase = checker.ControlCanceled
			return persist(next)
		}
		if err != nil {
			return err
		}
		if control.Phase == checker.ControlStartSent && len(spec.Volumes) > 0 {
			lookup := op
			lookup.ID = 0 // recovery retains the original activation operation
			refs, err := m.driver.originalVolumes(spec, control.Target.TaskKey, lookup)
			if err != nil {
				return err
			}
			err = m.driver.Volumes.RecoverExistingStart(ctx, refs, control.Target.NativeID, control.Target.StartedAt)
			orphaned := m.orphanedSent(control, checker.ControlView{NativeID: status.NativeID, StartedAt: status.StartedAt, Running: status.Running})
			if errors.Is(err, reconcile.ErrPending) && orphaned {
				// The process that sent this Start is gone and the container
				// did not start: release its activation grant, then cancel.
				if err = m.driver.Volumes.AbandonExistingStart(ctx, refs, control.Target.NativeID, control.Target.StartedAt, control.Target.Generation); err != nil {
					return m.holdSent(control, "abandon the volume grant", err)
				}
				next := control
				next.Phase = checker.ControlCanceled
				return persist(next)
			}
			if errors.Is(err, volumes.ErrActivation) {
				// The volume bindings no longer describe this Start (they
				// were stopped, closed or released after it, or name another
				// container), so neither recovery above can ever answer. The
				// container itself still can: a new StartedAt means the Start
				// ran, and Observe below completes it; the same StartedAt, not
				// running, from a sender that is gone means it never will.
				// Either way a grant this Task generation still holds for it
				// is released with that outcome.
				switch lostVolumeStart(control, status.NativeID, status.StartedAt, orphaned) {
				case reconcile.EffectApplied:
					err = m.driver.Volumes.ReleaseLostStart(refs, control.Target.Generation, reconcile.EffectApplied)
				case reconcile.EffectNotApplied:
					if err = m.driver.Volumes.ReleaseLostStart(refs, control.Target.Generation, reconcile.EffectNotApplied); err != nil {
						return m.holdSent(control, "release the lost Start's volume grant", err)
					}
					next := control
					next.Phase = checker.ControlCanceled
					return persist(next)
				}
			}
			if err != nil {
				err = m.holdSent(control, "recover the volume Start", err)
				if record.State.Pending != nil || record.State.Desired.Resource != record.State.Applied {
					return errors.Join(reconcile.ErrPending, err)
				}
				return err
			}
		}
		view := checker.ControlView{NativeID: status.NativeID, StartedAt: status.StartedAt, Running: status.Running, Startable: status.Startable}
		next, err := control.Observe(view)
		if err != nil {
			return err
		}
		if next != control {
			if next.Phase == checker.ControlCanceled {
				if err = cancelUnsent(); err != nil {
					return err
				}
			}
			if err = persist(next); err != nil {
				return err
			}
		}
		if control.Terminal() {
			return nil
		}
		if (control.Phase != checker.ControlStartSent || len(spec.Volumes) == 0) && m.orphanedSent(control, view) {
			next := control
			next.Phase = checker.ControlCanceled
			return persist(next)
		}
		current := record.State.Pending == nil && !record.State.Stopped && record.State.Desired.Present && record.State.Desired.Resource == record.State.Applied && record.State.Desired.Revision == control.Target.Revision && !spec.Lifecycle.Drain
		if !current && (control.Phase == checker.ControlPrepared || control.Phase == checker.ControlStopped) {
			if err = cancelUnsent(); err != nil {
				return err
			}
			next := control
			next.Phase = checker.ControlCanceled
			return persist(next)
		}
		action := control.Next(view)
		if !allowEffects || !current || action == checker.KeepContainer {
			return reconcile.ErrPending
		}
		// The requested control owns Stop authorization. TaskAuthority admits
		// creation/activation and may correctly deny a stopped desired state;
		// applying it to Stop would cancel the very stop that set that state.
		// A restart still rechecks activation immediately before its Start.
		if err = authorize(ctx); err == nil && action == checker.StartContainer && m.driver.Authority != nil {
			err = m.driver.Authority(ctx, control.Target.TaskKey, op)
		}
		if err != nil && errors.Is(err, reconcile.ErrPending) {
			// No answer yet is not a refusal: the control stays where it is
			// and the next pass asks again.
			return err
		}
		if err != nil {
			if cancelErr := cancelUnsent(); cancelErr != nil {
				return errors.Join(err, cancelErr)
			}
			next := control
			next.Phase = checker.ControlCanceled
			return errors.Join(err, persist(next))
		}
		fresh, err := m.statusRecord(ctx, control.Target.TaskKey, record, false, false, false)
		if err != nil {
			return err
		}
		if fresh.StartedAt != status.StartedAt || fresh.Running != status.Running {
			continue
		}
		if action == checker.StopContainer {
			policy, err := engine.StopPolicyFromSpec(op.Target.Spec)
			if err != nil {
				return err
			}
			if err = engine.CheckStopBudget(ctx, policy); err != nil {
				return err
			}
			next, err := control.Dispatch(action)
			if err != nil {
				return err
			}
			m.markSent(next)
			if err = persist(next); err != nil {
				return err
			}
			if err = m.driver.Engine.StopContainer(ctx, control.Target.NativeID, policy); err != nil {
				return err
			}
		} else if len(spec.Volumes) > 0 {
			lookup := op
			lookup.ID = 0 // the activation keeps the creating operation
			refs, err := m.driver.originalVolumes(spec, control.Target.TaskKey, lookup)
			if err != nil {
				return err
			}
			err = m.driver.Volumes.StartExisting(ctx, refs, control.Target.NativeID, control.Target.StartedAt, func() error {
				next, err := control.Dispatch(checker.StartContainer)
				if err != nil {
					return err
				}
				m.markSent(next)
				return persist(next)
			})
			if errors.Is(err, engine.ErrBindBeforeRequest) || errors.Is(err, volumes.ErrStartRefused) {
				// Its activation grant is already released.
				next := control
				next.Phase = checker.ControlCanceled
				return errors.Join(err, persist(next))
			}
			if err != nil {
				return err
			}
			m.driver.startedRoutes(ctx, control.Target.TaskKey, op)
		} else {
			next, err := control.Dispatch(checker.StartContainer)
			if err != nil {
				return err
			}
			m.markSent(next)
			if err = persist(next); err != nil {
				return err
			}
			if err = m.driver.Engine.ContainerStart(ctx, control.Target.NativeID); err != nil {
				if !engine.StartRefused(err) {
					return err
				}
				// The engine answered that it did not start the container
				// (e.g. "runc create failed"): no Start is left in flight,
				// so start-sent would never see a new StartedAt.
				canceled := next
				canceled.Phase = checker.ControlCanceled
				return errors.Join(err, persist(canceled))
			}
			m.driver.startedRoutes(ctx, control.Target.TaskKey, op)
		}
	}
	return reconcile.ErrPending
}

// orphanSentAfter is how long a process waits before it treats a Stop or
// Start sent by an earlier process as gone: room for a request the engine
// still held in its queue when that process died.
var orphanSentAfter = 5 * time.Minute

func sentKey(c checker.ContainerControl) string { return c.RunID + "\x00" + c.Target.TaskKey }

// orphanedSent reports whether a stop-sent or start-sent control was sent
// by an earlier sfcd process and can no longer complete. ContainerStop and
// ContainerStart are synchronous calls inside the process that sent them,
// and a later process never sends them again. Once that process is gone
// (this one did not send it and has run for orphanSentAfter), the request
// was either done by the engine, which changes StartedAt or stops the
// container and Observe settles it, or dropped. So the same StartedAt with
// the container still not where the action leads means nothing more will
// arrive. A Start with Volumes is asked only after RecoverExistingStart saw
// it did not start, and its activation grant is released before cancel.
func (m *Manager) orphanedSent(c checker.ContainerControl, v checker.ControlView) bool {
	if c.Phase != checker.ControlStartSent && c.Phase != checker.ControlStopSent || m.sent[sentKey(c)] || time.Since(m.opened) < orphanSentAfter {
		return false
	}
	if v.NativeID != c.Target.NativeID || v.StartedAt != c.Target.StartedAt {
		return false
	}
	if c.Phase == checker.ControlStartSent {
		return !v.Running
	}
	// stop-sent: a stopped, startable container is already Stopped by
	// Observe; what is left is one still running or not startable.
	return true
}

// lostVolumeStart decides a start-sent control whose volume bindings no
// longer describe it, from the container: EffectApplied when the same native
// shows a new StartedAt (the Start ran), EffectNotApplied when the orphan
// rule holds, and EffectUnknown (keep waiting) otherwise.
func lostVolumeStart(c checker.ContainerControl, native, startedAt string, orphaned bool) reconcile.Outcome {
	switch {
	case native == c.Target.NativeID && startedAt != "" && startedAt != c.Target.StartedAt:
		return reconcile.EffectApplied
	case orphaned:
		return reconcile.EffectNotApplied
	}
	return reconcile.EffectUnknown
}

// holdSent logs, once per control and reason, why a stop-sent or start-sent
// control stays where it is, and returns err; under controlMu.
func (m *Manager) holdSent(c checker.ContainerControl, step string, err error) error {
	why := string(c.Phase) + ": " + step + ": " + err.Error()
	key := sentKey(c)
	if m.held[key] != why {
		if m.held == nil {
			m.held = map[string]string{}
		}
		m.held[key] = why
		logsub.Infof(logsub.Engine, "task %s control %s held at %s (sent by this process: %t)", c.Target.TaskKey, c.RunID, why, m.sent[key])
	}
	return err
}

// markSent records that this process sent c's Stop or Start; under controlMu.
func (m *Manager) markSent(c checker.ContainerControl) {
	if m.sent == nil {
		m.sent = map[string]bool{}
	}
	m.sent[sentKey(c)] = true
}
