// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// The managed owner pass decides what it will touch before any native call.
// These plans are that decision for the app Bridge and app TUN steps, kept
// apart so a held app (heldApps, R18 S6d) can be checked without a native
// network.

// appBridgePlan is the app Bridge keys this owner pass acts on, sorted: the
// keys the native manager knows (known) and the keys this node should own.
// Managed network sources are left out (the managed Bridge step owns them),
// and so are the Bridges of a held, retiring or not executing app: nothing
// builds or removes them in this pass. A known key with no committed source
// stays in; the pass refuses it unless its row is empty.
func appBridgePlan(self [32]byte, known []string, projection control.ResourceProjection, apps control.Apps, held heldApps) []string {
	keys := slices.Clone(known)
	for key, goal := range projection.Goals {
		if goal.Bridge != nil && goal.Goal.Owner == self && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	plan := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.HasPrefix(key, tenancy.ManagedNetworkSourcePrefix) {
			continue
		}
		if goal, exists := projection.Goals[key]; exists && goal.Bridge != nil && goal.Goal.Owner == self {
			if held.holds(goal.Goal.Tenant, goal.Goal.App) {
				continue
			}
			if inventory, exists := apps.Inventory(goal.Goal.Tenant, goal.Goal.App); exists {
				_, retiring := inventory.Retirement()
				_, executing := inventory.Execution()
				if retiring || !executing {
					continue
				}
			}
		}
		plan = append(plan, key)
	}
	return plan
}

// appTunnelStep is one applied app TUN step this node owns.
type appTunnelStep struct {
	app   control.AppView
	key   string
	stage deployment.StageRecord
}

// tunnelPlanApps is what appTunnelPlan reads of the committed apps.
type tunnelPlanApps interface {
	Records() []control.AppView
	Retiring(tenant, app string) bool
	TunnelSteps(app control.AppView, self [32]byte) []appTunnelStep
}

// appTunnelPlan is the applied app TUN steps this owner pass observes, by
// app and then step order. A held or retiring app is left out.
func appTunnelPlan(self [32]byte, apps tunnelPlanApps, held heldApps) []appTunnelStep {
	var plan []appTunnelStep
	for _, app := range apps.Records() {
		if held.holds(app.Tenant, app.App) || apps.Retiring(app.Tenant, app.App) {
			continue
		}
		plan = append(plan, apps.TunnelSteps(app, self)...)
	}
	return plan
}

// committedTunnels reads tunnelPlanApps from the committed apps.
type committedTunnels struct{ apps control.Apps }

func (c committedTunnels) Records() []control.AppView { return c.apps.Records() }

func (c committedTunnels) Retiring(tenant, app string) bool {
	inventory, ok := c.apps.Inventory(tenant, app)
	if !ok {
		return false
	}
	_, retiring := inventory.Retirement()
	return retiring
}

// TunnelSteps is app's applied TUN steps that self owns.
func (c committedTunnels) TunnelSteps(app control.AppView, self [32]byte) []appTunnelStep {
	e, ok := c.apps.Execution(app.Tenant, app.App)
	if !ok {
		return nil
	}
	var steps []appTunnelStep
	for _, step := range e.Steps() {
		if step.Kind != "tunnel" || step.Owner != self {
			continue
		}
		stage, ok := e.Stage(step.Key)
		if !ok || stage.Command == nil || stage.Result == nil || stage.Result.Code != state.Applied {
			continue
		}
		steps = append(steps, appTunnelStep{app: app, key: step.Key, stage: stage})
	}
	return steps
}
