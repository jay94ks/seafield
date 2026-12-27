// SPDX-License-Identifier: Apache-2.0

package deployment

import "slices"

// TrimRetiredBackends drops each stored listener observation that names a
// backend no longer current. An observation reports one moment: a write that
// lets a generation go must not be refused because an earlier report names
// it. The report is signed whole, so it cannot be cut down; the listener's
// next report takes its place. The Revision does not change.
//
// uses buildinfo.AppRetiredBackendReportV1.
func (a Inventory) TrimRetiredBackends() (Inventory, error) {
	e, ok := a.Execution()
	if !ok {
		return a, nil
	}
	var stale []int
	for i, stage := range e.d.Stages {
		o := stage.Observation
		if o == nil || e.d.Plan.Steps[i].Kind != "ingress" {
			continue
		}
		if slices.ContainsFunc(o.IngressBackends, func(ref ObjectRef) bool { return !e.IngressBackendCurrent(ref) }) ||
			slices.ContainsFunc(o.IngressDrained, func(ref ObjectRef) bool { return !e.ingressDrainedCurrent(i, ref) }) {
			stale = append(stale, i)
		}
	}
	if len(stale) == 0 {
		return a, nil
	}
	next, err := e.cloneAt(e.d.Revision)
	if err != nil {
		return a, err
	}
	for _, i := range stale {
		next.d.Stages[i].Observation = nil
	}
	a.d.Active, a.raw = &next.d, nil
	return a, nil
}
