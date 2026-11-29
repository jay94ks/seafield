// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"github.com/jay94ks/seafield/internal/logsub"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/workload"
)

// rootAdmission: may tenant run a root-mode container on this server now?
// node.yaml containers.root first, and it is final; then the system
// administrator's grant (devel/design/root-containers.md).
func (r *Runtime) rootAdmission(s state.State, tenant string) error {
	if !r.rootPolicy.RootAllowed(tenant) {
		return workload.ErrRootNotAllowed
	}
	grants, err := r.controlPolicy.RootGrants(s)
	if err != nil {
		return err
	}
	if !grants.Allows(r.rootNode, tenant) {
		return workload.ErrRootNotGranted
	}
	return nil
}

// reconcileRootContainers stops this server's running root-mode Tasks that
// are no longer allowed: at the first pass after sfcd starts (node.yaml
// may have dropped a tenant) and whenever the grants change (a revoke).
func (r *Runtime) reconcileRootContainers(ctx context.Context, view cluster.View) error {
	if r.workload == nil {
		return nil
	}
	grants, err := r.controlPolicy.RootGrants(view.State)
	if err != nil {
		return err
	}
	if r.rootSwept && grants.Revision == r.rootSeen {
		return nil
	}
	stopped, err := r.workload.StopRootTasks(ctx, func(_, tenant string) bool {
		return r.rootPolicy.RootAllowed(tenant) && grants.Allows(r.rootNode, tenant)
	})
	for _, key := range stopped {
		logsub.Infof(logsub.Engine, "root container %s stopped: root mode is no longer allowed or granted for its tenant on this server", key)
	}
	if err != nil {
		return err
	}
	r.rootSeen, r.rootSwept = grants.Revision, true
	return nil
}
