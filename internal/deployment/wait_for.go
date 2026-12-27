// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
)

// WaitFor is one entry of services.<name>.x-sfc.wait_for: a service of the
// same tenant that has to be healthy (or running) before sfcd starts this one
// again on its own, after a reboot or an abnormal end. It never holds a
// deploy. An empty App is this app.
type WaitFor struct {
	App       string `yaml:"app,omitempty" json:",omitempty"`
	Service   string `yaml:"service" json:",omitempty"`
	Condition string `yaml:"condition,omitempty" json:",omitempty"`
}

const (
	WaitForHealthy = "service_healthy"
	WaitForStarted = "service_started"
	maxWaitFor     = 8
)

// FeatureWaitFor is the PlanningContext feature of a cluster whose every node
// knows x-sfc.wait_for (AppWaitForV1).
const FeatureWaitFor = "app-wait-for"

// Needs is the condition with its default.
func (w WaitFor) Needs() string { return cmp.Or(w.Condition, WaitForHealthy) }

// checkWaitFor refuses the entries no start could ever satisfy. A service or
// an app that does not exist is not refused: it may be deployed later
// (MissingWaitTargets).
func (c Compose) checkWaitFor() error {
	own := func(w WaitFor) bool { return w.App == "" || w.App == c.Name }
	// In name order: every node gives the same refusal.
	names := make([]string, 0, len(c.Services))
	for name := range c.Services {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		s := c.Services[name]
		p := "services." + name + ".x-sfc.wait_for"
		if len(s.Sfc.WaitFor) > maxWaitFor {
			return inputError("INVALID_WAIT_FOR", p)
		}
		for i, w := range s.Sfc.WaitFor {
			at := p + "[" + strconv.Itoa(i) + "]"
			if !identifier(w.Service) || w.App != "" && !identifier(w.App) || w.Needs() != WaitForHealthy && w.Needs() != WaitForStarted {
				return inputError("INVALID_WAIT_FOR", at)
			}
			if slices.ContainsFunc(s.Sfc.WaitFor[:i], func(o WaitFor) bool { return o.Service == w.Service && (o.App == w.App || own(o) && own(w)) }) {
				return inputError("INVALID_WAIT_FOR", at)
			}
			if !own(w) {
				continue
			}
			if w.Service == name {
				return inputError("WAIT_FOR_SELF", at)
			}
			if target, exists := c.Services[w.Service]; exists && w.Needs() == WaitForHealthy && !target.hasReadiness() {
				return inputError("WAIT_FOR_NEEDS_HEALTHCHECK", at)
			}
		}
	}
	// A cycle inside one file: none of its services would be started again.
	done := map[string]int{} // 1 on the path, 2 finished
	var walk func(string) bool
	walk = func(name string) bool {
		if done[name] != 0 {
			return done[name] == 2
		}
		done[name] = 1
		for _, w := range c.Services[name].Sfc.WaitFor {
			if _, exists := c.Services[w.Service]; exists && own(w) && !walk(w.Service) {
				return false
			}
		}
		done[name] = 2
		return true
	}
	for _, name := range names {
		if !walk(name) {
			return inputError("WAIT_FOR_CYCLE", "services."+name+".x-sfc.wait_for")
		}
	}
	return nil
}

func (c Compose) usesWaitFor() bool {
	for _, s := range c.Services {
		if len(s.Sfc.WaitFor) != 0 {
			return true
		}
	}
	return false
}

// ServiceWait is one wait_for entry of a plan, with the app named.
type ServiceWait struct {
	Service   string // the service that waits
	App       string
	Target    string
	Condition string
}

// Waits lists the plan's wait_for entries, by service and then as written.
func (b Blueprint) Waits() []ServiceWait {
	var names []string
	for name, s := range b.d.Input.Services {
		if len(s.Sfc.WaitFor) != 0 {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var out []ServiceWait
	for _, name := range names {
		for _, w := range b.d.Input.Services[name].Sfc.WaitFor {
			out = append(out, ServiceWait{name, cmp.Or(w.App, b.d.App), w.Service, w.Needs()})
		}
	}
	return out
}

// HasService reports whether the plan declares the service.
func (b Blueprint) HasService(name string) bool {
	_, ok := b.d.Input.Services[name]
	return ok
}

// Exposed reports whether the plan's gateway lines reach the service or
// another of its services depends on it: stopping it for good then leaves
// something without what it needs.
func (b Blueprint) Exposed(service string) bool {
	for _, s := range b.d.Input.Services {
		if _, depends := s.DependsOn[service]; depends {
			return true
		}
	}
	for _, step := range b.d.Steps {
		var d IngressDeclaration
		if step.Kind != "ingress" || json.Unmarshal(step.Goal, &d) != nil {
			continue
		}
		if d.Backend.Service == service || slices.ContainsFunc(d.Routes, func(r IngressRouteDeclaration) bool { return r.Service == service }) {
			return true
		}
	}
	return false
}
