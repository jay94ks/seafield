// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// recordLostListeners has the leader record, once each, the listeners whose
// server was removed. It reports whether it committed a record.
func (r *Runtime) recordLostListeners(ctx context.Context, v cluster.View, apps control.Apps) (bool, error) {
	if !r.Engine().IsLeader() || !r.Engine().ClusterFeatures().Has(buildinfo.AppLostListenerV1) {
		return false, nil
	}
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return false, err
	}
	// One app's failure must not keep the losses of the others unrecorded.
	var failures []error
	for _, app := range apps.Records() {
		inventory, ok := apps.Inventory(app.Tenant, app.App)
		if !ok {
			continue
		}
		execution, running := inventory.Execution()
		for _, l := range inventory.HeldListeners() {
			if members.PresentKey(l.Owner) {
				continue
			}
			// Its server can no longer collect the result of a command that
			// took effect, so the leader does before it records the loss.
			action := "listener-lost"
			if running {
				if stage, ok := execution.StageCommand(l.Key); ok && stage.Command != nil && stage.Result == nil {
					if _, done := v.State.LookupResult(*stage.Command); done {
						action = "collect"
					}
				}
			}
			if err := r.sendAppProgress(ctx, r.newAppProgress(v, app, action, l.Key, nil)); err != nil {
				failures = append(failures, fmt.Errorf("app %s/%s: %s of the lost listener %s of %s: %w", app.Tenant, app.App, action, l.Key, l.Node, err))
				break
			}
			if action == "listener-lost" {
				slog.Warn("the listener's server was removed: the app no longer waits for it", "tenant", app.Tenant, "app", app.App, "listener", l.Key, "server", l.Node, "next", "sfcli node cleanup "+l.Node)
			}
			return true, errors.Join(failures...)
		}
	}
	return false, errors.Join(failures...)
}
