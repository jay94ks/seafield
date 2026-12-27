// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/wait"
)

// The permissions that lapse on their own (the backend grant table after
// grantTableMaxAge, a route gate after routeFlowPermitDuration) are renewed
// each on a loop of its own: a module step that is slow or hangs must not
// make a working node refuse what it serves. Both read committed state only.

// grantLoop renews the backend grant table. Contact is an input: the table
// follows ClusterFeatures, which a peer's contact changes.
func (r *Runtime) grantLoop() *wait.Loop {
	return r.permitLoop("grants", wait.Step{Name: "ingress-grants",
		On:    []wait.Source{wait.On(wait.Wake, wakeRaftObjects, wakeModulesKey), wait.On(wait.Leader), wait.On(wait.Contact)},
		Drift: managedEvery,
		Run: func(ctx context.Context) (wait.Result, error) {
			if d := time.Duration(r.grantsHold.Load()); d > 0 {
				select {
				case <-time.After(d):
				case <-ctx.Done():
					return wait.Result{}, ctx.Err()
				}
			}
			v, err := r.Engine().Read(ctx, false)
			if err != nil {
				return wait.Result{}, err
			}
			return wait.Result{}, r.reconcileBackendGrants(ctx, v)
		}})
}

// HoldGrants makes every renewal of this node's grant table start that much
// later, as on a node that is behind (cluster tests).
func (r *Runtime) HoldGrants(d time.Duration) { r.grantsHold.Store(int64(d)) }

// routeGateLoop renews the route gates. While the ingress blocks are not
// applied it renews none, so they lapse.
func (r *Runtime) routeGateLoop() *wait.Loop {
	return r.permitLoop("route-gates", wait.Step{Name: "route-gates",
		On:    []wait.Source{wait.On(wait.Wake, wakeRaftObjects, wakeModulesKey, wakeRouteGates), wait.On(wait.Leader)},
		Drift: moduleDrift,
		Run: func(ctx context.Context) (wait.Result, error) {
			if r.ingressBlocksFailed.Load() {
				return wait.Result{Next: time.Now().Add(blocksHeldRecheck)}, nil
			}
			v, err := r.Engine().Read(ctx, false)
			if err != nil {
				return wait.Result{}, err
			}
			err = r.refreshExistingRouteGates(v)
			return wait.Result{Next: r.routeGatesDue(time.Now())}, err
		}})
}

func (r *Runtime) permitLoop(name string, step wait.Step) *wait.Loop {
	return &wait.Loop{Name: name, Hub: r.waits, Steps: []wait.Step{step}, Problem: func(step string, err error) {
		r.problems.observe(logsub.Engine, name, step, err)
	}}
}
