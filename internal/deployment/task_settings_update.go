// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/workload"
)

// TaskSettingsRuntimeUpdate reports whether a Task's next goal differs from
// its committed original only in settings applied to the running container
// (devel/design/zero-downtime-apply.md Z2):
//
//   - `cpus`, `mem_limit`, `mem_reservation`: the engine's resource update
//     (docker update); removing one needs a new container (0 leaves it as is).
//   - `stop_grace_period`: used only when sfcd stops the container; sfcd
//     passes it with its stop request. (`stop_signal` is part of the
//     resolved process and the engine's config, so it is replaced.)
//   - `x-sfc.ready`: sfcd's own readiness probe.
//   - `labels`: kept in the cluster record only; containers carry sfcd's
//     identity labels, never user labels.
//   - `healthcheck` (declared before and after) and the max-size/max-file
//     values of `logging` (Z7): the engine's running update (sfed purpose
//     41). A node whose engine lacks it fails the update with that reason.
//
// Anything else, including the network set, dependencies, identity or
// activation, returns false. It is a judgment input for Inventory.Changes,
// not a mutation grant.
func TaskSettingsRuntimeUpdate(claim Claim, step Step) bool {
	if claim.Removed || claim.Retained || claim.Result.Code != state.Applied || claim.Step.Kind != "task" || step.Kind != "task" || claim.Step.Key != step.Key || claim.Step.Node != step.Node || claim.Step.Owner != step.Owner || !bytes.Equal(goal(claim.Step.Dependencies), goal(step.Dependencies)) || !slices.Equal(claim.Step.Identity, step.Identity) || !bytes.Equal(goal(claim.Step.Activation), goal(step.Activation)) {
		return false
	}
	var original GoalCommand
	if json.Unmarshal([]byte(claim.Command.Value), &original) != nil {
		return false
	}
	return taskSettingsOnly(original, step)
}

// taskSettingsOnly is TaskSettingsRuntimeUpdate over the committed goal alone.
func taskSettingsOnly(original GoalCommand, step Step) bool {
	var before, after ComposeService
	if step.Kind != "task" || original.Kind != "task" || original.Node != step.Node || original.Owner != step.Owner || original.Lifecycle != nil || !bytes.Equal(goal(original.Activation), goal(step.Activation)) || json.Unmarshal(original.Config, &before) != nil || json.Unmarshal(step.Goal, &after) != nil {
		return false
	}
	if bytes.Equal(goal(before), goal(after)) {
		return false // nothing changed: Keep, not an update
	}
	if before.Memory != "" && after.Memory == "" || before.MemoryReservation != "" && after.MemoryReservation == "" || before.CPUs != "" && after.CPUs == "" {
		// The engine's update cannot lift a limit (0 leaves it as it is).
		return false
	}
	if !runningHealthcheckChange(before.Healthcheck, after.Healthcheck) || !runningLoggingChange(before.Logging, after.Logging) {
		return false
	}
	return bytes.Equal(goal(withoutRuntimeSettings(before)), goal(withoutRuntimeSettings(after)))
}

// runningHealthcheckChange: the engine's running update sets a whole
// healthcheck, so both sides must declare one; a declared one merges with
// the image's own like at creation (TaskRecipeSettings). Adding or removing
// the declaration changes what the image's healthcheck means: replaced.
func runningHealthcheckChange(before, after *Healthcheck) bool {
	return before == nil && after == nil || before != nil && after != nil
}

// runningLoggingChange: only the values of max-size and max-file may change
// on a running container (engine.RunningLogKeys); the driver and the set of
// declared options stay.
func runningLoggingChange(before, after *workload.LogPolicy) bool {
	if before == nil || after == nil {
		return before == nil && after == nil
	}
	if before.Driver != after.Driver || len(before.Options) != len(after.Options) {
		return false
	}
	for key, value := range before.Options {
		next, kept := after.Options[key]
		if !kept || next != value && !slices.Contains(engine.RunningLogKeys, key) {
			return false
		}
	}
	return true
}

func withoutRuntimeSettings(s ComposeService) ComposeService {
	s.CPUs, s.Memory, s.MemoryReservation = "", "", ""
	s.StopGracePeriod = ""
	s.Labels = nil
	s.Sfc.Readiness = nil
	s.Healthcheck = nil
	s.Logging = nil
	return s
}
