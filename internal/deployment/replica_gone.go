// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// FeatureReplicaGone is the PlanningContext feature of a begin-app entry that
// uses buildinfo.AppReplicaGoneV1.
const FeatureReplicaGone = "app-replica-gone"

// ReplicaGone says the plan recorded app-replica-gone.
func (b Blueprint) ReplicaGone() bool { return b.d.ReplicaGone }

// leftReplicaPresent reports whether current holds a Task of the app that
// b does not name although its file has the service.
func leftReplicaPresent(current map[string]state.Object, b Blueprint) bool {
	named := map[string]bool{}
	for _, step := range b.d.Steps {
		named[step.Key] = true
	}
	prefix := "workload/task/" + b.d.Tenant + "/" + b.d.App + "/"
	for key, object := range current {
		if !object.Present || named[key] || !strings.HasPrefix(key, prefix) {
			continue
		}
		if service, _, _ := strings.Cut(key[len(prefix):], "/"); b.DeclaresService(service) {
			return true
		}
	}
	return false
}

// leftReplicas lists the Tasks and private inputs that the plan no longer
// names although its file still has their service: the servers or the count of
// the service changed. They are removed once the Tasks of the plan serve. A
// service that left the file is not listed; only a prune removes it.
func (a Inventory) leftReplicas(b Blueprint) map[string]bool {
	if !b.d.ReplicaGone {
		return nil
	}
	named := map[string]bool{}
	for _, step := range b.d.Steps {
		named[step.Key] = true
	}
	left := map[string]bool{}
	for _, claim := range a.d.Claims {
		if claim.Removed || claim.Step.Kind != "task" || claim.Step.Retain || named[claim.Step.Key] {
			continue
		}
		var service ComposeService
		if json.Unmarshal(claim.Step.Goal, &service) != nil {
			continue
		}
		instance, err := TaskInstanceForKey(a.d.Tenant, a.d.App, claim.Step.Key, service)
		if err != nil || !b.DeclaresService(instance.Service) {
			continue
		}
		left[claim.Step.Key] = true
		inputs := strings.Replace(claim.Step.Key, "workload/task/", "workload/inputs/", 1)
		if i := a.claim(inputs); i >= 0 && !a.d.Claims[i].Removed && !named[inputs] {
			left[inputs] = true
		}
	}
	return left
}
