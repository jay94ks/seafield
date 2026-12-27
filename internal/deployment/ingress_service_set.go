// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"slices"
	"strings"
)

// claimServiceSet says the ingress the claim ran was started or carried on
// with ServiceSet: its native does not depend on its service list.
func claimServiceSet(claim Claim) bool {
	var g GoalCommand
	return json.Unmarshal([]byte(claim.Command.Value), &g) == nil && g.ServiceSet
}

// ingressServices is the services (not ports) an ingress declaration reaches.
func ingressServices(i IngressDeclaration) []string {
	var out []string
	for _, r := range IngressRoutes(i) {
		out = append(out, r.Service+":"+itoa(int(r.Port)))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// IngressServiceChange names the services that join and leave between the
// ingress the claim ran and step (each "service:port"), for a diff line.
func IngressServiceChange(claim Claim, step Step) (joins, leaves []string, ok bool) {
	var original GoalCommand
	var before, after IngressDeclaration
	if json.Unmarshal([]byte(claim.Command.Value), &original) != nil || json.Unmarshal(original.Config, &before) != nil || json.Unmarshal(step.Goal, &after) != nil {
		return nil, nil, false
	}
	b, a := ingressServices(before), ingressServices(after)
	for _, s := range a {
		if !slices.Contains(b, s) {
			joins = append(joins, s)
		}
	}
	for _, s := range b {
		if !slices.Contains(a, s) {
			leaves = append(leaves, s)
		}
	}
	return joins, leaves, true
}

// sameKeptServices says every service both declarations reach is reached the
// same way: what it takes to be the same backend (network, port, health path,
// aliases, node) is unchanged. A service on one side only joins or leaves.
func sameKeptServices(before, after IngressDeclaration) bool {
	keep := func(i IngressDeclaration) map[string][]string {
		m := map[string][]string{}
		for _, r := range IngressRoutes(i) {
			k := r.Service + ":" + itoa(int(r.Port))
			m[k] = append(m[k], string(goal(routeBackend{r.Service, r.Network, r.Port, r.HealthPath, r.Aliases, r.Node})))
		}
		for k := range m {
			slices.Sort(m[k])
			m[k] = slices.Compact(m[k])
		}
		return m
	}
	b, a := keep(before), keep(after)
	for k, v := range b {
		if w, both := a[k]; both && !slices.Equal(v, w) {
			return false
		}
	}
	return true
}

// serviceSetMark says whether the ingress step carries ServiceSet: its native
// has to take its service list as a moving part. That is a new ingress (claim
// nil or removed) when the feature is on, one already marked (the mark stays
// once set, whatever the feature says), and one this deploy really gives
// another set of services. An ingress left as it is stays as it is, so turning
// the feature on changes no plan by itself. An ingress that follows no task
// has no dynamic service list to move.
func serviceSetMark(claim *Claim, step Step, on, replicas bool) bool {
	if step.Kind != "ingress" || len(step.Identity) == 0 {
		return false
	}
	switch {
	case claim == nil || claim.Removed:
		return on
	case claimServiceSet(*claim):
		return true
	case on && !claim.Retained:
		joins, leaves, ok := IngressServiceChange(*claim, step)
		// With replicas, another set of Tasks behind a service that stays (a
		// replica more or less) moves the same way.
		return ok && (len(joins)+len(leaves) != 0 || replicas && !slices.Equal(claim.Step.Identity, step.Identity))
	}
	return false
}

// serviceSetKeys is the keys of the plan's ingress steps that carry
// ServiceSet when b is begun on a: what Execution.ServiceSets records.
func (a Inventory) serviceSetKeys(b Blueprint) []string {
	var keys []string
	for _, s := range b.d.Steps {
		var claim *Claim
		if at := a.claim(s.Key); at >= 0 {
			claim = &a.d.Claims[at]
		}
		if serviceSetMark(claim, s, a.serviceSet(), a.replicaSet()) {
			keys = append(keys, s.Key)
		}
	}
	return keys
}

// ServiceChangeText says what services an ingress step joins or leaves, for
// the diff: "serves admin too", "no longer serves admin".
func ServiceChangeText(claim Claim, step Step) string {
	joins, leaves, ok := IngressServiceChange(claim, step)
	if !ok {
		return ""
	}
	var parts []string
	if len(joins) != 0 {
		parts = append(parts, "serves "+strings.Join(joins, ", ")+" too")
	}
	if len(leaves) != 0 {
		parts = append(parts, "no longer serves "+strings.Join(leaves, ", "))
	}
	return strings.Join(parts, "; ")
}

// resourceParts splits a resource key into its kind and the path after the
// tenant and app ("workload/task/tenant/app/web/node-a/r1" is task, [web
// node-a r1]).
func resourceParts(key string) (kind string, rest []string) {
	parts := strings.Split(key, "/")
	if len(parts) < 5 {
		return "", nil
	}
	return parts[1], parts[4:]
}

// serviceSetDependencyDiffs says what of an ingress step's dependencies and
// followed tasks a service that stays does not account for. A service that
// joins brings its tasks and the networks it reaches; one that leaves takes
// its tasks and the networks no service that stays reaches; the rest is equal.
func serviceSetDependencyDiffs(claim Claim, step Step, replicas bool) []string {
	var original GoalCommand
	var before, after IngressDeclaration
	if json.Unmarshal([]byte(claim.Command.Value), &original) != nil || json.Unmarshal(original.Config, &before) != nil || json.Unmarshal(step.Goal, &after) != nil {
		return []string{"the original ingress command"}
	}
	names := func(i IngressDeclaration) map[string]bool {
		m := map[string]bool{}
		for _, r := range IngressRoutes(i) {
			m[r.Service] = true
		}
		return m
	}
	b, a := names(before), names(after)
	joins, leaves := map[string]bool{}, map[string]bool{}
	for s := range a {
		if !b[s] {
			joins[s] = true
		}
	}
	for s := range b {
		if !a[s] {
			leaves[s] = true
		}
	}
	// The networks each side's services reach.
	reach := func(i IngressDeclaration, in func(string) bool) map[string]bool {
		m := map[string]bool{}
		for _, r := range IngressRoutes(i) {
			if in(r.Service) && r.Network != "" {
				m[r.Network] = true
			}
		}
		return m
	}
	joined := reach(after, func(s string) bool { return joins[s] })
	left := reach(before, func(s string) bool { return leaves[s] })
	kept := reach(after, func(s string) bool { return !joins[s] })
	belongs := func(key string, services, networks map[string]bool) bool {
		kind, rest := resourceParts(key)
		if len(rest) == 0 {
			return false
		}
		if kind == "task" {
			return services[rest[0]]
		}
		return networks[rest[0]]
	}
	// With replicas, the Tasks of a service that stays move with the service
	// list: which of them there are is not part of the native.
	stays := map[string]bool{}
	for s := range a {
		stays[s] = replicas && b[s]
	}
	var diffs []string
	var tasks, deps []string
	for _, k := range step.Identity {
		if !slices.Contains(claim.Step.Identity, k) && !belongs(k, joins, nil) && !belongs(k, stays, nil) {
			tasks = append(tasks, k)
		}
	}
	for _, k := range claim.Step.Identity {
		if !slices.Contains(step.Identity, k) && !belongs(k, leaves, nil) && !belongs(k, stays, nil) {
			tasks = append(tasks, k)
		}
	}
	known := func(list []Dependency, d Dependency) bool { return slices.Contains(list, d) }
	for _, d := range step.Dependencies {
		if !known(claim.Step.Dependencies, d) && !belongs(d.Key, joins, joined) && !(replicas && belongs(d.Key, stays, kept)) {
			deps = append(deps, d.Key)
		}
	}
	for _, d := range claim.Step.Dependencies {
		if known(step.Dependencies, d) {
			continue
		}
		kind, rest := resourceParts(d.Key)
		if len(rest) != 0 && (kind == "task" && (leaves[rest[0]] || stays[rest[0]]) || kind != "task" && left[rest[0]] && !kept[rest[0]]) {
			continue
		}
		deps = append(deps, d.Key)
	}
	if len(tasks) != 0 {
		diffs = append(diffs, "followed backend tasks of a service the ingress keeps ("+strings.Join(tasks, ", ")+")")
	}
	if len(deps) != 0 {
		diffs = append(diffs, "backend dependencies of a service the ingress keeps ("+strings.Join(deps, ", ")+")")
	}
	return diffs
}
