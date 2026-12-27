// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/workload"
)

// A deploy that took over a stalled one leaves the stalled generation behind
// (deployment.AbandonedGeneration). Its node stops it and signs that it is
// gone once the object holds the new generation; the new one starts after
// that (see reconcileAppWorkload).

// closeAbandonedGenerations advances the closing of this server's abandoned
// generations by at most one report, and reports whether it committed one.
// The leader lets go of those whose server a node cleanup removed.
func (r *Runtime) closeAbandonedGenerations(ctx context.Context, v cluster.View, apps control.Apps) (bool, error) {
	cleaned := r.controlPolicy.CleanedKey(v.State)
	var failures []error
	for _, app := range apps.Records() {
		e, ok := apps.Execution(app.Tenant, app.App)
		if !ok {
			continue
		}
		for _, key := range e.AbandonedOpen() {
			stage, _ := e.Stage(key)
			left := stage.Abandoned
			generation := left.Result.Generation
			// While the object holds it, nothing has replaced it: a down
			// retires it with the rest of the app.
			if o := v.State.Object(key); o.Present && o.Generation == generation {
				continue
			}
			mine := left.Step.Owner == r.Identity.Public
			if !mine && !(cleaned(left.Step.Owner) && r.Engine().IsLeader()) {
				continue
			}
			if listener, used := e.AbandonedInUse(key, cleaned); used && mine {
				r.noteAppWait(app, e.Revision(), "abandoned/"+key, fmt.Sprintf("the listener %s has not yet left the abandoned generation %d", listener, generation))
				continue
			}
			var changed bool
			var err error
			if mine {
				changed, err = r.closeAbandoned(ctx, v, apps, app, left)
			} else {
				changed, err = true, r.abandonedGone(ctx, v, app, key, control.AppAbandonedGone{Generation: generation})
			}
			reason := ""
			if errors.Is(err, reconcile.ErrPending) {
				reason, err = err.Error(), nil
			}
			r.noteAppWait(app, e.Revision(), "abandoned/"+key, reason)
			if err != nil {
				failures = append(failures, fmt.Errorf("app %s/%s: abandoned %s generation %d: %w", app.Tenant, app.App, key, generation, err))
				continue
			}
			if changed {
				return true, errors.Join(failures...)
			}
		}
	}
	return false, errors.Join(failures...)
}

func (r *Runtime) abandonedGone(ctx context.Context, v cluster.View, app control.AppView, key string, gone control.AppAbandonedGone) error {
	report := r.newAppProgress(v, app, "abandoned-gone", key, nil)
	report.Abandoned = &gone
	report.RetiredBackends = r.Engine().ClusterFeatures().Has(buildinfo.AppRetiredBackendReportV1)
	return r.sendAppProgress(ctx, report)
}

// closeAbandoned stops one abandoned generation on this server, releases its
// binding and signs that it is gone.
func (r *Runtime) closeAbandoned(ctx context.Context, v cluster.View, apps control.Apps, app control.AppView, left *deployment.AbandonedGeneration) (bool, error) {
	key, generation := left.Step.Key, left.Result.Generation
	ref := deployment.ObjectRef{Key: key, Generation: generation, Revision: left.Result.Revision}
	switch left.Step.Kind {
	case "task":
		if r.workload == nil {
			return false, fmt.Errorf("this server has no task adapter: %w", reconcile.ErrPending)
		}
		parked, err := r.parkedOriginal(key, generation)
		if err != nil {
			return false, err
		}
		if !parked {
			if parked, err = r.parkAbandoned(ctx, key, generation); err != nil {
				return false, err
			}
		}
		var gone bool
		if parked {
			if err = r.workload.RetireParked(ctx, key, v.State.Object(key).Revision, generation); err != nil {
				return false, fmt.Errorf("stopping it: %w", err)
			}
			gone, err = r.workload.ParkedGone(ctx, key, generation)
		} else {
			gone, err = r.workload.GenerationGone(ctx, key, generation)
		}
		if err != nil {
			return false, err
		}
		if !gone {
			return false, fmt.Errorf("the abandoned generation %d is still stopping: %w", generation, reconcile.ErrPending)
		}
		if task, b, exists := apps.GenerationBinding(key, generation); exists {
			observation, proof, err := r.CollectAppTaskClosure(ctx, control.AppBindingRequest{Task: task, Digest: b.Digest()})
			if err != nil {
				return false, fmt.Errorf("input closure: %w", err)
			}
			report := r.newAppProgress(v, app, "release-inputs", key, &observation)
			report.Release = &control.AppBindingRelease{Digest: b.Digest(), Proof: proof}
			return true, r.sendAppProgress(ctx, report)
		}
		if gone, err = r.supersededGone(ctx, key, generation); err != nil {
			return false, err
		} else if !gone {
			return false, fmt.Errorf("the abandoned generation %d is still stopping: %w", generation, reconcile.ErrPending)
		}
	case "inputs":
		inventory, _ := apps.Inventory(app.Tenant, app.App)
		claim, ok := inventory.AbandonedClaim(ref)
		if !ok {
			return false, deployment.ErrInputs
		}
		projection, held, err := r.claimProjection(claim)
		if err != nil {
			return false, err
		}
		store, err := r.appProjectionStore()
		if err != nil {
			return false, err
		}
		gone := !held
		if held {
			if gone, err = store.Gone(projection); err != nil {
				return false, err
			}
		}
		if !gone {
			if err = store.DrainReplaced(ctx, projection, v.State.Object(key).Revision); err != nil {
				return false, err
			}
			if gone, err = store.Gone(projection); err != nil {
				return false, err
			}
		}
		if !gone {
			return false, fmt.Errorf("its input projection is still draining: %w", reconcile.ErrPending)
		}
		// The leader refuses the report while the Task's binding of this
		// generation is open.
		if _, _, open := apps.GenerationBinding(taskOfInputs(key), generation); open {
			return false, fmt.Errorf("the task's binding of generation %d is still open: %w", generation, reconcile.ErrPending)
		}
	default:
		return false, deployment.ErrInputs
	}
	signature := ed25519.Sign(r.Identity.Private, schema.GoneBytes(r.controlPolicy.Cluster, key, generation, []byte(left.Command.Value)))
	return true, r.abandonedGone(ctx, v, app, key, control.AppAbandonedGone{Generation: generation, Gone: signature})
}

// parkAbandoned moves the abandoned generation of key aside, running or not,
// and reports whether a parked record holds it. A command of it still in
// flight is stepped first.
func (r *Runtime) parkAbandoned(ctx context.Context, key string, generation uint64) (bool, error) {
	row, err := r.workload.View(key)
	if errors.Is(err, storage.ErrMissing) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if p := row.State.Pending; p != nil && row.State.Desired.Generation == generation {
		// An abandoned generation gets no container made for it, and an
		// Apply of it that cannot finish is turned round.
		if p.Kind == reconcile.Apply && p.Target.Generation == generation && (!row.State.Applied.Present || row.State.Applied.Generation == generation) {
			parked, err := r.workload.StepAbandoned(ctx, key, generation)
			if parked || err != nil {
				return parked, err
			}
		} else if err = r.workload.Step(ctx, key); err != nil {
			return false, err
		}
		return false, fmt.Errorf("a command of the abandoned generation %d is still running: %w", generation, reconcile.ErrPending)
	}
	if workload.NeverStarted(row, generation) {
		return true, r.workload.ParkNeverStarted(key, generation)
	}
	if !row.State.Applied.Present || row.State.Applied.Generation != generation {
		return false, nil
	}
	return true, r.workload.ParkAbandoned(key, generation)
}

// taskOfInputs is the Task key of the inputs key key.
func taskOfInputs(key string) string {
	return strings.Replace(key, "workload/inputs/", "workload/task/", 1)
}
