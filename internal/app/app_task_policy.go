// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// advanceAppTaskEngineRestarts reports each of this owner's app Tasks that
// the engine stopped while it ran (engine_stopped.go: an engine stop, sfcd
// engine-stop, a server reboot) so it starts again by the ordinary task
// restart path. A Task that ended on its own is not on that list and keeps
// restart=no. Nothing is sent until every member has
// AppTaskEngineRestartV1; until then the Task stays exited, as before.
func (r *Runtime) advanceAppTaskEngineRestarts(ctx context.Context, v cluster.View, apps control.Apps) (bool, error) {
	if r.reports == nil {
		return false, nil
	}
	kept := r.Engine().ClusterFeatures().Has(buildinfo.AppKeptTaskStartV1)
	work := apps.AppTaskWork(r.Identity.Public, kept)
	r.pruneStartTries(work, apps.StandaloneWork(r.Identity.Public, r.Engine().ClusterFeatures().Has(buildinfo.AppStandaloneAgainV1)))
	r.sendHeldGiveUps()
	for _, w := range work {
		// The pause stopped it: its start tries are left as they are, and it
		// starts after the pause by its mark.
		if w.Target.NativeID != "" && r.pausedNative(w.Target.NativeID) {
			continue
		}
		if !w.Exited {
			r.exitedTaskStays(w, "")
		} else if apps.TaskStarted(r.Identity.Public, w.Target) {
			continue // running again; the stored exit is the one before
		}
		if apps.TaskRestartPending(r.Identity.Public, w.Target.Instance) {
			continue
		}
		seen := r.startSeenOf(apps, w.Target, w.Registration, w.Exited, w.ExitCode, w.ExitedAt)
		var answer func() startAnswer
		if len(w.Waits) > 0 || w.ExitCheck {
			seen.Ordinary = w.Ordinary
			if seen.Ordinary && seen.Exited {
				if !seen.Stopped && apps.UserControlledStart(r.Identity.Public, w.Target.Instance, w.Target.NativeID, seen.Started) {
					seen.Controlled = true
				}
				seen.OOM = r.endedForMemory(ctx, w.Target)
			}
			// wait_for first; the script is asked once that is satisfied.
			// Neither while a deploy of the app is under way: it may wait for
			// this container before it starts what is waited for.
			answer = func() startAnswer {
				if !w.Ordinary {
					return startAnswer{Kind: startReady, Released: "a deploy of the app is under way"}
				}
				a := startAnswer{Kind: startReady}
				if len(w.Waits) > 0 {
					a = r.waitAnswer(ctx, v, apps, w)
				}
				if a.Kind == startReady && w.ExitCheck {
					a = r.exitStartAnswer(ctx, w, seen)
				}
				return a
			}
		}
		if !r.stepStartTry(seen, answer) {
			if w.Exited {
				r.exitedTaskStays(w, r.whyStays(w.Target.NativeID))
			}
			continue
		}
		reason := "engine-stopped"
		if row, ok := r.startTryOf(w.Target.NativeID); ok && row.Ended {
			reason = control.AppTaskEnded
		}
		q := control.AppTaskPolicyReport{Schema: 1, Kind: "app-task-policy", Action: "restart", Reason: reason, Tenant: w.Tenant, App: w.App, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Registration: w.Registration, Target: w.Target, RootRevision: v.State.Object(control.AppsKey).Revision, Expected: v.State.Object(control.AppsKey).Revision, Epoch: v.State.ModuleEpoch(), At: time.Now().Unix()}
		if r.Identity.Public != q.Reporter {
			original := r.Identity.Public
			q.ResourceOwner = &original
		}
		q.TaskStart = r.Engine().ClusterFeatures().Has(buildinfo.AppTaskStartV1)
		q.KeptTask = kept
		q.Signature = r.sign(control.AppTaskPolicyBytes(q))
		if code, why := r.controlPolicy.ExplainAppTaskPolicy(v.State, q); code != state.Applied {
			r.exitedTaskStays(w, fmt.Sprintf("the engine stopped it, but its start is refused: code=%d %s", code, why))
			if due, ok := apps.AppStartDue(r.Identity.Public, w.Target.Instance); ok && q.TaskStart && code == state.TaskRestartPending {
				r.wakeAt(due)
			}
			continue
		}
		raw, _ := json.Marshal(q)
		reply, err := r.appCall(ctx, "app-task-policy-report", raw)
		if err != nil {
			return false, err
		}
		if reply.Committed == nil {
			return false, reconcile.ErrPending
		}
		if reply.Committed.Result.Code == state.Applied {
			r.logStartTry(w.Target.Instance, w.Target.NativeID)
			return true, nil
		}
		r.exitedTaskStays(w, fmt.Sprintf("the engine stopped it, but the cluster refused its start: code=%d", reply.Committed.Result.Code))
	}
	return false, nil
}

// endedForMemory reads from the engine whether the ended container was killed
// for memory; an unreadable container counts as not.
func (r *Runtime) endedForMemory(ctx context.Context, t containerops.Target) bool {
	if r.workload == nil {
		return false
	}
	oom, err := r.workload.EndedForMemory(ctx, t)
	if err != nil {
		logsub.Changed(logsub.Engine, "start-oom/"+t.Instance, "task %s: why it ended cannot be read: %v", t.Instance, err)
	}
	return oom
}

// exitedTaskStays logs why an exited app Task is not started again, once per
// reason and start of the container. An empty why forgets a running Task.
func (r *Runtime) exitedTaskStays(w control.AppTaskWork, why string) {
	key := w.Target.Instance
	if why == "" {
		delete(r.exitedStays, key)
		return
	}
	said := w.Target.NativeID + " " + w.Target.StartedAt + " " + why
	if r.exitedStays[key] == said {
		return
	}
	if r.exitedStays == nil {
		r.exitedStays = map[string]string{}
	}
	r.exitedStays[key] = said
	logsub.Infof(logsub.Engine, "task %s stays stopped: %s", key, why)
}

// wakeAt wakes a module pass at due (Unix seconds), for a start that may be
// planned only then. Nothing is written while it waits.
func (r *Runtime) wakeAt(due uint64) {
	now := uint64(time.Now().Unix())
	for {
		set := r.startWake.Load()
		if set > now && set <= due {
			return
		}
		if r.startWake.CompareAndSwap(set, due) {
			break
		}
	}
	time.AfterFunc(time.Duration(max(due, now)-now+1)*time.Second, func() {
		if r.ctx.Err() == nil {
			r.wakeModules()
		}
	})
}
