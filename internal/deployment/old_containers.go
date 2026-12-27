// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// An app registered from an export may still run in the cluster it came from.
// Its first deployment has one "fetch-images" step on every node that gets a
// Task, which confirms the node's engine holds the images, and then one
// "stop-old" step on every node that carries old owner labels: the node stops
// the app's old containers. The stops follow the images and what the new
// containers need (inputs, volumes, networks), and no Task of the plan is
// created or started until all of them are applied.

// OldContainerStop is the goal of a stop-old step.
type OldContainerStop struct {
	Owners []string // org.sfc.owner values of the node's old cluster, sorted
}

// NodeImages is the goal of a fetch-images step.
type NodeImages struct {
	Images []string // images of the node's Tasks as the file names them, sorted
}

const (
	stopOldKind     = "stop-old"
	fetchImagesKind = "fetch-images"
)

// cutoverKind reports a step that exists only to replace old containers. It
// makes nothing that a later deployment or "down" has to drain.
func cutoverKind(kind string) bool { return kind == stopOldKind || kind == fetchImagesKind }

func addOldStops(ctx PlanningContext, app string, known map[string]Step, member func(string) (PlanningNode, bool), add func(Step) error, key func(string, string) string) error {
	old := ctx.OldContainers[app]
	if len(old) == 0 {
		return nil
	}
	// A Task that waits for another to run is committed only once that one
	// runs, which is after the stop; so are its inputs. The stop cannot wait
	// for those.
	later := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for k, s := range known {
			if s.Kind == "task" && !later[k] && slices.ContainsFunc(s.Dependencies, func(d Dependency) bool {
				return known[d.Key].Kind == "task" && (d.Condition != Committed || later[d.Key])
			}) {
				later[k], changed = true, true
			}
		}
	}
	var deps []Dependency
	for _, k := range mapKeys(known) {
		switch known[k].Kind {
		case "inputs":
			if slices.ContainsFunc(known[k].Identity, func(task string) bool { return later[task] }) {
				continue
			}
			deps = append(deps, Dependency{k, Applied})
		case "volume", "bridge", "tunnel", "network-ref":
			deps = append(deps, Dependency{k, Applied})
		}
	}
	images := map[string][]string{}
	for _, k := range mapKeys(known) {
		if known[k].Kind != "task" {
			continue
		}
		var service ComposeService
		if json.Unmarshal(known[k].Goal, &service) != nil {
			return ErrInputs
		}
		images[known[k].Node] = append(images[known[k].Node], service.Image)
	}
	var fetched []Dependency
	for _, node := range mapKeys(images) {
		n, ok := member(node)
		if !ok {
			return inputError("NODE_ADMISSION_REQUIRED", node)
		}
		slices.Sort(images[node])
		step := Step{Key: key(fetchImagesKind, node), Kind: fetchImagesKind, Node: node, Owner: n.Key, Goal: goal(NodeImages{Images: slices.Compact(images[node])}), Completion: Applied}
		if err := add(step); err != nil {
			return err
		}
		fetched = append(fetched, Dependency{step.Key, Applied})
	}
	for _, node := range mapKeys(old) {
		// A cordoned node takes no new work and still runs what it ran; a
		// node the tenant has no grant on never ran the app's containers.
		n, ok := member(node)
		if !ok || len(old[node]) == 0 {
			continue
		}
		if err := add(Step{Key: key(stopOldKind, node), Kind: stopOldKind, Node: node, Owner: n.Key, Goal: goal(OldContainerStop{Owners: slices.Clone(old[node])}), Dependencies: slices.Concat(deps, fetched), Completion: Applied}); err != nil {
			return err
		}
	}
	return nil
}

// OldStopsPending lists the nodes whose stop-old step is not applied yet. No
// Task of the plan is created before it is empty.
func (e Execution) OldStopsPending() []string {
	var out []string
	for i, s := range e.d.Plan.Steps {
		if s.Kind != stopOldKind {
			continue
		}
		stage := e.d.Stages[i]
		if stage.Result == nil || stage.Result.Code != state.Applied || stage.Observation == nil || !stage.Observation.Applied {
			out = append(out, s.Node)
		}
	}
	return out
}

// deleteOnly reports a claim whose goal nothing runs from: retiring it is one
// delete of the goal, with no drain and no proof from an owner.
func deleteOnly(c Claim) bool {
	return c.Step.Owner == ([32]byte{}) && c.Step.Kind == "delivery" || cutoverKind(c.Step.Kind)
}
