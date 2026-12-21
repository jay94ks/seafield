// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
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
		if !w.Exited || !r.stoppedByEngine(w.Target.NativeID) || apps.TaskRestartPending(r.Identity.Public, w.Target.Instance) {
			return false, nil
		}
		q := control.AppTaskPolicyReport{Schema: 1, Kind: "app-task-policy", Action: "restart", Reason: "engine-stopped", Tenant: w.Tenant, App: w.App, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Registration: w.Registration, Target: w.Target, RootRevision: v.State.Object(control.AppsKey).Revision, Expected: v.State.Object(control.AppsKey).Revision, Epoch: v.State.ModuleEpoch(), At: time.Now().Unix()}
		if r.Identity.Public != q.Reporter {
			original := r.Identity.Public
			q.ResourceOwner = &original
		}
		q.Signature = r.sign(control.AppTaskPolicyBytes(q))
		if code := r.controlPolicy.CheckAppTaskPolicy(v.State, q); code != state.Applied {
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
		return false, nil
	})
}
