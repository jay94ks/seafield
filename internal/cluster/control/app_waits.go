// SPDX-License-Identifier: Apache-2.0

package control

import "github.com/jay94ks/seafield/internal/deployment"

// AppWait is one wait_for entry of a deployed app (`app show`).
type AppWait struct {
	deployment.ServiceWait
	// Missing: the app or the service it names is not there.
	Missing bool `json:",omitempty"`
}

// hasService reports whether the tenant's app has the service: in plan when
// app is the one being planned, else in what that app deployed last.
func (a Apps) hasService(tenant, app, service string, planned string, plan *deployment.Blueprint) bool {
	if plan != nil && app == planned {
		return plan.HasService(service)
	}
	i, exists := a.Inventory(tenant, app)
	if !exists {
		return false
	}
	e, ok := i.Execution()
	return ok && e.Blueprint().HasService(service)
}

// ServiceAvailable reports whether at least one container of the service
// that the app holds runs, and serves when healthy is set: of the running
// deploy or of an older one that is still up. stopped names containers this
// server knows the engine stopped. lost reports a server this one is not
// connected to: an older generation's observation is never expired, so what
// its containers do is not known.
func (a Apps) ServiceAvailable(tenant, app, service string, healthy bool, now uint64, lost func([32]byte) bool, stopped func(string) bool) bool {
	e, exists := a.entries[appKey(tenant, app)]
	if !exists {
		return false
	}
	for _, c := range e.Inventory.Claims() {
		if c.Step.Kind != "task" {
			continue
		}
		_, _, instance, err := deployment.TaskFromKey(c.Step.Key)
		if err != nil || instance.Service != service {
			continue
		}
		if lost != nil && lost(c.Step.Owner) {
			continue
		}
		o := e.observed(c, true).Observation
		if o == nil || !o.Live(now) || !o.Applied || o.Released || o.Stopped || o.Gone || o.Exit != nil || healthy && !o.Healthy {
			continue
		}
		if stopped == nil || !stopped(o.Native) {
			return true
		}
	}
	return false
}

func (a Apps) missingWaitTargets(tenant, app string, plan deployment.Blueprint) []deployment.ServiceWait {
	var out []deployment.ServiceWait
	for _, w := range plan.Waits() {
		if !a.hasService(tenant, w.App, w.Target, app, &plan) {
			out = append(out, w)
		}
	}
	return out
}

func (a Apps) waitsOf(tenant, app string) []AppWait {
	i, exists := a.Inventory(tenant, app)
	if !exists {
		return nil
	}
	e, ok := i.Execution()
	if !ok {
		return nil
	}
	var out []AppWait
	for _, w := range e.Blueprint().Waits() {
		out = append(out, AppWait{ServiceWait: w, Missing: !a.hasService(tenant, w.App, w.Target, "", nil)})
	}
	return out
}
