// SPDX-License-Identifier: Apache-2.0

package app

import "github.com/jay94ks/seafield/internal/deployment"

// HoldPrepare makes this server leave a step of an app unprepared while hold
// answers true. It is for tests with real nodes that need one order of steps;
// sfcd never calls it.
func (r *Runtime) HoldPrepare(hold func(deployment.Execution, deployment.Step) bool) {
	r.holdPrepare.Store(&hold)
}

func (r *Runtime) prepareHeld(e deployment.Execution, step deployment.Step) bool {
	hold := r.holdPrepare.Load()
	return hold != nil && (*hold)(e, step)
}
