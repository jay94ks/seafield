// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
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
	return holdEachApp("engine-restart", apps.AppTaskWork(r.Identity.Public), func(w control.AppTaskWork) (string, string) { return w.Tenant, w.App }, func(w control.AppTaskWork) (bool, error) {
		if !w.Exited {
			r.exitedTaskStays(w, "")
			return false, nil
		}
		if apps.TaskStarted(r.Identity.Public, w.Target) {
			return false, nil // running again; the stored exit is the one before
		}
		if !r.stoppedByEngine(w.Target.NativeID) {
			r.exitedTaskStays(w, "the engine did not report that it stopped it, so it ended on its own")
			return false, nil
		}
		if apps.TaskRestartPending(r.Identity.Public, w.Target.Instance) {
			return false, nil
		}
		q := control.AppTaskPolicyReport{Schema: 1, Kind: "app-task-policy", Action: "restart", Reason: "engine-stopped", Tenant: w.Tenant, App: w.App, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Registration: w.Registration, Target: w.Target, RootRevision: v.State.Object(control.AppsKey).Revision, Expected: v.State.Object(control.AppsKey).Revision, Epoch: v.State.ModuleEpoch(), At: time.Now().Unix()}
		if r.Identity.Public != q.Reporter {
			original := r.Identity.Public
			q.ResourceOwner = &original
		}
		q.Signature = r.sign(control.AppTaskPolicyBytes(q))
		if code, why := r.controlPolicy.ExplainAppTaskPolicy(v.State, q); code != state.Applied {
			r.exitedTaskStays(w, fmt.Sprintf("the engine stopped it, but its start is refused: code=%d %s", code, why))
			if due, ok := apps.AppStartDue(r.Identity.Public, w.Target.Instance); ok && code == state.TaskRestartPending {
				r.wakeAt(due)
			}
			return false, nil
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
			logsub.Infof(logsub.Engine, "task %s: the engine stopped it while it ran; starting it again", w.Target.Instance)
			return true, nil
		}
		r.exitedTaskStays(w, fmt.Sprintf("the engine stopped it, but the cluster refused its start: code=%d", reply.Committed.Result.Code))
		return false, nil
	})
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
