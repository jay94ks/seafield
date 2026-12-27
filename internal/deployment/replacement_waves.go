// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// ReplacementWave is a read-only stop-set from the SAME lifetime closure as
// Inventory.Retire. Targets identify original claims, not native closure or a
// grant to start the next wave. A replacement needs positive retirement and
// fresh health before another node can be changed.
type ReplacementWave struct {
	Node    string
	Tasks   []string
	Targets []ObjectRef
	// Surge starts the new generation of each Task next to the old one on
	// the same server and stops the old one only after the new one is
	// healthy and the listeners drained it (devel/design/zero-downtime-apply.md).
	// Such a wave holds Tasks only.
	Surge bool `json:",omitempty"`
	// Close marks a wave of a LineClose or Prune plan that only stops what
	// left the file; it has no server and lists no Task. As the last wave it
	// starts in "surging", where every other step is applied next to them,
	// and stops them once the ingresses the plan creates or changes are
	// healthy. As the first wave, before Task waves, it stops at once what
	// cannot wait: ingresses that send to a Task stopped before or with them
	// (they could not drain it), and the removed Tasks that would otherwise
	// stop a Task which may surge (removedAhead).
	Close bool `json:",omitempty"`
}

type ReplacementPlan struct {
	Required bool
	// All: the one wave stops the whole cross-node closure at once (the user
	// asked for it, app-replace-all); its Node is empty and it never surges.
	All bool `json:",omitempty"`
	// LineClose: the plan was made with app-ingress-line-close and removes an
	// ingress that left the file (Inventory.ClosingLine).
	LineClose bool `json:",omitempty"`
	// Prune: the deploy removes what left the file, and a Close wave at the
	// end stops it once the rest of the deploy is in place.
	Prune       bool   `json:",omitempty"`
	BlockedCode string `json:",omitempty"`
	Blocker     string `json:",omitempty"`
	Waves       []ReplacementWave
}

// FeaturePruneRemoved is the PlanningContext feature of a begin-app entry
// that uses buildinfo.AppPruneRemovedV1.
const FeaturePruneRemoved = "app-prune-removed"

// FeaturePruneAsked is the PlanningContext feature of a deploy that asked to
// prune; a file that follows Git asks through its sync.prune instead.
const FeaturePruneAsked = "prune-asked"

// closable reports whether a Close wave may hold key: an ingress, and in a
// pruning plan any resource of the app.
func closable(tenant, app, key string, prune bool) bool {
	kinds := []string{"ingress"}
	if prune {
		kinds = []string{"task", "inputs", "bridge", "tunnel", "network-ref", "dns", "route", "registry", "delivery", "ingress"}
	}
	return slices.ContainsFunc(kinds, func(kind string) bool {
		_, err := ResourceIDFromKey(kind, tenant, app, key)
		return err == nil
	})
}

func (p ReplacementPlan) Valid(tenant, app string) bool {
	if !p.Required || !identifier(tenant) || !identifier(app) || len(p.Waves) > 128 {
		return false
	}
	if p.BlockedCode != "" {
		if len(p.Waves) != 0 {
			return false
		}
		switch p.BlockedCode {
		case "ORIGINAL_OPERATION_PENDING":
			return p.Blocker == "" || identifier(p.Blocker)
		case "ROLLING_DEPENDENCY_CONFLICT":
			_, err := ResourceIDFromKey("task", tenant, app, p.Blocker)
			return err == nil
		default:
			return false
		}
	}
	if p.Blocker != "" || len(p.Waves) == 0 {
		return false
	}
	if p.All {
		// One explicit kind: a single wave of no node, never surging.
		w := p.Waves[0]
		return len(p.Waves) == 1 && w.Node == "" && !w.Surge && len(w.Targets) != 0 && len(w.Targets) <= 1024 && len(w.Tasks) <= 128 && slices.IsSorted(w.Tasks)
	}
	// A node has one wave, or two of which exactly one surges.
	nodes, sources := map[string]bool{}, map[string]bool{}
	surged := map[string]bool{}
	seconds := map[string]bool{}
	for at, wave := range p.Waves {
		if wave.Close {
			if !p.LineClose && !p.Prune || at != 0 && at+1 != len(p.Waves) || len(p.Waves) == 2 && p.Waves[0].Close && p.Waves[1].Close || wave.Node != "" || len(wave.Tasks) != 0 || wave.Surge || len(wave.Targets) == 0 || len(wave.Targets) > 1024 {
				return false
			}
			for index, ref := range wave.Targets {
				if !closable(tenant, app, ref.Key, p.Prune) || ref.Generation == 0 || ref.Revision < ref.Generation || sources[ref.Key] || index > 0 && wave.Targets[index-1].Key >= ref.Key || len(sources) >= 1024 {
					return false
				}
				sources[ref.Key] = true
			}
			continue
		}
		if !identifier(wave.Node) || nodes[wave.Node] && (seconds[wave.Node] || surged[wave.Node] == wave.Surge) || len(wave.Targets) == 0 || len(wave.Targets) > 1024 || len(wave.Tasks) > 128 || !slices.IsSorted(wave.Tasks) {
			return false
		}
		if nodes[wave.Node] {
			seconds[wave.Node] = true
		}
		nodes[wave.Node], surged[wave.Node] = true, wave.Surge
		if wave.Surge && len(wave.Tasks) == 0 {
			return false
		}
		inWave := map[string]bool{}
		for index, ref := range wave.Targets {
			if ref.Generation == 0 || ref.Revision < ref.Generation || sources[ref.Key] || index > 0 && wave.Targets[index-1].Key >= ref.Key {
				return false
			}
			scoped := false
			for _, kind := range []string{"task", "inputs", "bridge", "tunnel", "network-ref", "dns", "route", "volume", "namespace", "registry", "delivery", "ingress"} {
				if _, err := ResourceIDFromKey(kind, tenant, app, ref.Key); err == nil {
					scoped = true
					break
				}
			}
			if wave.Surge {
				_, task := ResourceIDFromKey("task", tenant, app, ref.Key)
				_, inputs := ResourceIDFromKey("inputs", tenant, app, ref.Key)
				scoped = scoped && (task == nil || inputs == nil)
			}
			if !scoped || len(sources) >= 1024 {
				return false
			}
			sources[ref.Key], inWave[ref.Key] = true, true
		}
		for index, key := range wave.Tasks {
			if !inWave[key] || index > 0 && wave.Tasks[index-1] == key {
				return false
			}
			if _, err := ResourceIDFromKey("task", tenant, app, key); err != nil {
				return false
			}
		}
	}
	return true
}

// ReplacementPlan projects node-at-a-time replacement from accepted ownership
// and the target graph. It neither edits source nor fabricates an intermediate
// all-new app, allocation, stopped writer, or successful Task observation.
func (a Inventory) ReplacementPlan(b Blueprint, prune bool) (*ReplacementPlan, error) {
	return a.replacementPlan(b, prune, false, false)
}

// DeployReplacementPlan is ReplacementPlan for an explicit app deploy: an
// edited Task kept alone on its node (its command, image or environment
// changed) is replaced in one wave on that node too. Without this, Begin had
// no stop set for it and refused every such edit as TRANSITION_REQUIRED.
// CD and drain keep ReplacementPlan; their own transitions cover that case.
func (a Inventory) DeployReplacementPlan(b Blueprint, prune bool) (*ReplacementPlan, error) {
	return a.replacementPlan(b, prune, true, false)
}

// DeploySurgePlan is DeployReplacementPlan where every server supports
// FeatureTaskSurge: waves whose Tasks may run twice are marked Surge.
func (a Inventory) DeploySurgePlan(b Blueprint, prune bool) (*ReplacementPlan, error) {
	return a.replacementPlan(b, prune, true, true)
}

func (a Inventory) replacementPlan(b Blueprint, prune, edits, surge bool) (*ReplacementPlan, error) {
	return a.replacementPlanWith(b, prune, edits, surge, splitRule{}, nil)
}

// split is app-wave-split: a node's stop-first wave hands the Tasks that may
// surge to a wave of their own.
func (a Inventory) replacementPlanWith(b Blueprint, prune, edits, surge bool, split splitRule, tags map[string]string) (*ReplacementPlan, error) {
	plan, err := a.rollingReplacementPlan(b, prune, edits, surge, split, tags)
	if err != nil || plan == nil || !b.d.ReplaceAll || plan.BlockedCode != "ROLLING_DEPENDENCY_CONFLICT" {
		// Not blocked by a cross-node stop set: replace-all plans it as usual.
		return plan, err
	}
	return a.replaceAllPlan(b, prune, tags)
}

// replaceAllPlan is the plan of a change whose stop set spans nodes, asked to
// replace at once: one wave holding the whole closure of every replaced or
// removed resource. Old stops before any new generation starts (never
// surging); the Execution then starts the new Tasks in depends_on order.
func (a Inventory) replaceAllPlan(b Blueprint, prune bool, tags map[string]string) (*ReplacementPlan, error) {
	a.planRunOnce = b.d.RunOnceEdges
	changes, err := a.changes(b, prune, tags)
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, change := range changes {
		if change.Action != "Replace" && change.Action != "Remove" {
			continue
		}
		at := a.claim(change.Key)
		if at < 0 || a.d.Claims[at].Removed {
			return nil, ErrInputs
		}
		keys = append(keys, change.Key)
	}
	slices.Sort(keys)
	closure, err := a.retirementSelection(keys, false)
	if err != nil {
		return nil, err
	}
	wave := ReplacementWave{Tasks: []string{}, Targets: []ObjectRef{}}
	for _, key := range mapKeys(closure) {
		claim := a.d.Claims[a.claim(key)]
		if claim.Step.Kind == "task" {
			wave.Tasks = append(wave.Tasks, key)
		}
		wave.Targets = append(wave.Targets, ObjectRef{Key: key, Generation: claim.Result.Generation, Revision: claim.Result.Revision})
	}
	if err := replaceAllBounds(len(wave.Tasks), len(wave.Targets)); err != nil {
		return nil, err
	}
	return &ReplacementPlan{Required: true, All: true, LineClose: a.closesLine(changes), Waves: []ReplacementWave{wave}}, nil
}

// closesLine reports whether changes remove an ingress under
// app-ingress-line-close.
func (a Inventory) closesLine(changes []Change) bool {
	return a.closeLines && slices.ContainsFunc(changes, func(c Change) bool {
		at := a.claim(c.Key)
		return c.Action == "Remove" && at >= 0 && a.d.Claims[at].Step.Kind == "ingress"
	})
}

// replaceAllBounds: a whole replacement is one wave, so the stop set must fit
// the bounds Valid() holds a wave to. Past them the plan is refused by name
// instead of becoming a plan the entry would reject as invalid.
func replaceAllBounds(tasks, targets int) error {
	if tasks > 128 || targets > 1024 {
		return &InputError{Code: "REPLACE_ALL_TOO_LARGE", Path: "replace-all"}
	}
	return nil
}

func (a Inventory) rollingReplacementPlan(b Blueprint, prune, edits, surge bool, split splitRule, tags map[string]string) (*ReplacementPlan, error) {
	a.planRunOnce = b.d.RunOnceEdges
	changes, err := a.changes(b, prune, tags)
	if err != nil {
		return nil, err
	}
	steps := map[string]Step{}
	counts := map[string]int{}
	for _, step := range b.d.Steps {
		steps[step.Key] = step
		if step.Kind == "task" {
			var service ComposeService
			if json.Unmarshal(step.Goal, &service) != nil {
				return nil, ErrInputs
			}
			instance, err := TaskInstanceForKey(a.d.Tenant, a.d.App, step.Key, service)
			if err != nil {
				return nil, err
			}
			counts[instance.Service]++
		}
	}
	oldCounts := map[string]int{}
	for _, claim := range a.d.Claims {
		if claim.Removed || claim.Step.Kind != "task" {
			continue
		}
		var service ComposeService
		if json.Unmarshal(claim.Step.Goal, &service) != nil {
			return nil, ErrInputs
		}
		instance, err := TaskInstanceForKey(a.d.Tenant, a.d.App, claim.Step.Key, service)
		if err != nil {
			return nil, err
		}
		oldCounts[instance.Service]++
	}
	replacements := map[string]bool{}
	// A line that left the file has no new step to run: only a stop set
	// takes its ingress down.
	lineClose := a.closesLine(changes)
	required := lineClose
	// What left the file has no new step. It runs until the rest of the
	// deploy is in place, unless the wave that replaces something it depends
	// on has to stop it.
	gone := map[string]bool{}
	left := a.leftReplicas(b)
	for _, change := range changes {
		if change.Action != "Replace" && change.Action != "Remove" {
			continue
		}
		at := a.claim(change.Key)
		if at < 0 || a.d.Claims[at].Removed {
			return nil, ErrInputs
		}
		replacements[change.Key] = true
		claim := a.d.Claims[at]
		if _, present := steps[change.Key]; !present && (prune && b.d.PruneRemoved || left[change.Key]) {
			gone[change.Key], required = true, true
		}
		if claim.Step.Kind == "task" {
			var service ComposeService
			if json.Unmarshal(claim.Step.Goal, &service) != nil {
				return nil, ErrInputs
			}
			instance, err := TaskInstanceForKey(a.d.Tenant, a.d.App, change.Key, service)
			if err != nil {
				return nil, err
			}
			target, present := steps[change.Key]
			relocated := present && (target.Node != claim.Step.Node || target.Owner != claim.Step.Owner)
			edited := edits && present && change.Action == "Replace"
			required = required || b.StandaloneName() != "" || counts[instance.Service] > 1 || oldCounts[instance.Service] > 1 || relocated || edited
		}
	}
	if !required {
		return nil, nil
	}
	result := &ReplacementPlan{Required: true, LineClose: lineClose, Waves: []ReplacementWave{}}
	if a.d.Retirement != nil || a.pendingSubmission() {
		result.BlockedCode = "ORIGINAL_OPERATION_PENDING"
		return result, nil
	}
	if execution, exists := a.Execution(); exists && execution.Status() != "Succeeded" && execution.Status() != "Closed" && !execution.replaceable() && a.taken == nil && !a.supersedes {
		result.BlockedCode = "ORIGINAL_OPERATION_PENDING"
		result.Blocker = execution.ActiveOperation()
		return result, nil
	}
	// Declaration order is the wave order. Key sorting within a wave makes
	// its exact stop set stable independently of map or claim insertion order.
	var nodes []string
	for _, name := range mapKeys(b.d.Input.Services) {
		instances, err := b.ServiceInstances(name)
		if err != nil {
			return nil, err
		}
		changing := false
		for _, instance := range instances {
			changing = changing || replacements[ResourceKey("task", a.d.Tenant, a.d.App, instance.ResourceID())]
		}
		if !changing {
			continue
		}
		for _, instance := range instances {
			if !slices.Contains(nodes, instance.Node) {
				nodes = append(nodes, instance.Node)
			}
		}
	}
	groups := map[string][]string{}
	var closing []string
	for _, key := range mapKeys(replacements) {
		claim := a.d.Claims[a.claim(key)]
		if claim.Step.Kind != "task" || gone[key] {
			continue
		}
		node := claim.Step.Node
		if target, exists := steps[key]; exists {
			node = target.Node
		}
		if !slices.Contains(nodes, node) {
			nodes = append(nodes, node)
		}
		groups[node] = append(groups[node], key)
	}
	// Task stop sets already include private inputs and listeners that bind
	// them. Add other explicitly changed roots only when no Task closure owns
	// that replacement. This avoids turning a listener's host into the owner
	// of every remote Task wave.
	byKey := map[string]Change{}
	for _, change := range changes {
		byKey[change.Key] = change
	}
	ahead := map[string]bool{}
	if surge && len(gone) != 0 {
		if ahead, err = a.removedAhead(groups, gone, steps, byKey); err != nil {
			return nil, err
		}
	}
	covered := maps.Clone(ahead)
	for _, node := range nodes {
		if len(groups[node]) == 0 {
			continue
		}
		closure, err := a.retirementSelection(groups[node], false)
		if err != nil {
			return nil, err
		}
		for key := range closure {
			covered[key] = true
		}
	}
	for _, key := range mapKeys(replacements) {
		if covered[key] {
			continue
		}
		claim := a.d.Claims[a.claim(key)]
		node := claim.Step.Node
		if target, exists := steps[key]; exists {
			node = target.Node
		} else if gone[key] || lineClose && claim.Step.Kind == "ingress" {
			// No Task stops it: it closes after everything else.
			closing = append(closing, key)
			continue
		}
		if node == "" {
			node = nodes[0]
		}
		if !slices.Contains(nodes, node) {
			nodes = append(nodes, node)
		}
		groups[node] = append(groups[node], key)
	}
	// A Task waits for a run-once producer to exit before it starts, so the
	// producer's wave goes first.
	before := map[string][]string{}
	for _, step := range b.d.Steps {
		if !b.d.RunOnceEdges || step.Kind != "task" || !replacements[step.Key] {
			continue
		}
		for _, d := range step.Dependencies {
			if producer := steps[d.Key]; startOnly(d) && replacements[d.Key] && producer.Node != step.Node {
				before[step.Node] = append(before[step.Node], producer.Node)
			}
		}
	}
	// first are Tasks whose part goes first when their node's wave is split.
	var seen map[string]bool
	build := func(first map[string]bool) error {
		order := orderNodes(nodes, before)
		// What the first Close wave stops is no server's wave to stop.
		seen = maps.Clone(ahead)
		result.Waves, result.BlockedCode, result.Blocker = []ReplacementWave{}, "", ""
		for _, node := range order {
			if len(groups[node]) == 0 {
				continue
			}
			closure, err := a.retirementSelection(groups[node], false)
			if err != nil {
				return err
			}
			wave := ReplacementWave{Node: node, Tasks: []string{}, Targets: []ObjectRef{}}
			for _, key := range mapKeys(closure) {
				if seen[key] {
					continue
				}
				claim := a.d.Claims[a.claim(key)]
				if claim.Step.Kind == "task" {
					ownerNode := claim.Step.Node
					if target, exists := steps[key]; exists {
						ownerNode = target.Node
					}
					if ownerNode != node {
						// A shared producer/depends_on edit requires several nodes to
						// stop at once. Do not label that unsafe closure a rolling update.
						result.BlockedCode, result.Blocker = "ROLLING_DEPENDENCY_CONFLICT", key
						result.Waves = nil
						return nil
					}
					wave.Tasks = append(wave.Tasks, key)
				}
				seen[key] = true
				wave.Targets = append(wave.Targets, ObjectRef{Key: key, Generation: claim.Result.Generation, Revision: claim.Result.Revision})
			}
			if len(wave.Targets) == 0 {
				continue
			}
			parts := []ReplacementWave{wave}
			if surge && split.on && !a.surgeWave(wave, steps, byKey) {
				divided, err := a.splitWave(b, wave, groups[node], seen, steps, byKey, split, first)
				if err != nil {
					return err
				}
				if divided != nil {
					parts = divided
				}
			}
			result.Waves = append(result.Waves, parts...)
		}
		if len(closing) != 0 || len(ahead) != 0 {
			first := ReplacementWave{Close: true, Tasks: []string{}, Targets: []ObjectRef{}}
			last := ReplacementWave{Close: true, Tasks: []string{}, Targets: []ObjectRef{}}
			for _, key := range mapKeys(ahead) {
				claim := a.d.Claims[a.claim(key)]
				first.Targets = append(first.Targets, ObjectRef{Key: key, Generation: claim.Result.Generation, Revision: claim.Result.Revision})
			}
			for _, key := range closing {
				if seen[key] {
					continue
				}
				claim := a.d.Claims[a.claim(key)]
				ref := ObjectRef{Key: key, Generation: claim.Result.Generation, Revision: claim.Result.Revision}
				// A closing listener cannot drain a backend: one that sends to
				// a Task a wave stops goes before the Task waves, which keeps
				// their surge.
				stopped := slices.ContainsFunc(claim.Step.Identity, func(task string) bool { return ahead[task] }) ||
					slices.ContainsFunc(result.Waves, func(w ReplacementWave) bool {
						return slices.ContainsFunc(w.Tasks, func(task string) bool { return slices.Contains(claim.Step.Identity, task) })
					})
				if stopped {
					first.Targets = append(first.Targets, ref)
				} else {
					last.Targets = append(last.Targets, ref)
				}
			}
			result.Prune = len(gone) != 0
			slices.SortFunc(first.Targets, func(x, y ObjectRef) int { return strings.Compare(x.Key, y.Key) })
			if len(first.Targets) != 0 {
				result.Waves = slices.Insert(result.Waves, 0, first)
			}
			if len(last.Targets) != 0 {
				result.Waves = append(result.Waves, last)
			}
		}
		return nil
	}
	if err := build(nil); err != nil || result.BlockedCode != "" {
		return result, err
	}
	// A listener names no backends while one of its services has none that is
	// healthy (app-verifying-takeover): the first surge wave that replaces
	// such a service goes before the listener's other surge waves. Two such
	// services on two servers have no order. Where what a server's Tasks wait
	// for already puts the other wave first, that order stays: the service is
	// then down until its own wave.
	if surge && split.follows {
		waits := maps.Clone(before)
		fixed := func(d downSurge, waves []ReplacementWave) bool {
			return waitsFor(waits, waves[d.first].Node, waves[d.other].Node)
		}
		down, stuck := a.downSurges(result.Waves, steps, byKey), []string{}
		moved := false
		for _, d := range down {
			if fixed(d, result.Waves) {
				continue
			}
			if !slices.Contains(stuck, d.task) {
				stuck = append(stuck, d.task)
			}
			if d.other < d.first {
				moved = true
				node := result.Waves[d.other].Node
				before[node] = append(before[node], result.Waves[d.first].Node)
			}
		}
		if moved {
			if err := build(nil); err != nil {
				return result, err
			}
			if result.BlockedCode != "" || slices.ContainsFunc(a.downSurges(result.Waves, steps, byKey), func(d downSurge) bool { return d.other < d.first && !fixed(d, result.Waves) }) {
				result.BlockedCode, result.Blocker, result.Waves = "ROLLING_DEPENDENCY_CONFLICT", strings.Join(stuck, " and "), nil
				return result, nil
			}
		}
	}
	// A surge wave waits for its listener, and the listener for the new Tasks
	// it serves (app-verifying-takeover): what those wait for and this plan
	// replaces goes in an earlier wave.
	if surge && split.follows {
		first, moved := map[string]bool{}, false
		followed := a.followedWaves(result.Waves, steps, byKey)
		for _, key := range mapKeys(followed) {
			at := followed[key]
			for _, dependency := range steps[key].Dependencies {
				producer := dependency.Key
				for later, wave := range result.Waves {
					if later <= at || !slices.Contains(wave.Tasks, producer) {
						continue
					}
					moved = true
					if node := result.Waves[at].Node; wave.Node != node {
						before[node] = append(before[node], wave.Node)
					} else {
						first[producer] = true
					}
				}
			}
		}
		if moved {
			if err := build(first); err != nil || result.BlockedCode != "" {
				return result, err
			}
		}
	}
	// A newly introduced startup edge must not deadlock the selected order
	// or consume an old replica's health as readiness for its new target.
	// A Task's position is that of the wave that holds it, or of its node's
	// first wave.
	positions, held := map[string]int{}, map[string]int{}
	for index, wave := range result.Waves {
		if _, ok := positions[wave.Node]; !ok {
			positions[wave.Node] = index
		}
		for _, key := range wave.Tasks {
			held[key] = index
		}
	}
	newWave := newTaskWaves(result.Waves, steps)
	var followed map[string]int
	if surge && split.follows {
		followed = a.followedWaves(result.Waves, steps, byKey)
	}
	position := func(key, node string) (int, bool) {
		if at, ok := followed[key]; ok {
			// It starts when what it needs is ready: with the surge wave,
			// or with an earlier wave of its server that waits for it.
			for index, wave := range result.Waves[:at] {
				if wave.Node == node && neededSteps(wave.Tasks, steps)[key] {
					return index, true
				}
			}
			return at, true
		}
		if at, ok := held[key]; ok {
			return at, true
		}
		if step, ok := steps[key]; ok && step.Kind == "task" && !step.BasePresent {
			return newWave(key, node)
		}
		at, ok := positions[node]
		return at, ok
	}
	for _, step := range b.d.Steps {
		at, ordered := position(step.Key, step.Node)
		if step.Kind != "task" || !ordered {
			continue
		}
		for _, dependency := range step.Dependencies {
			producer := steps[dependency.Key]
			later, scheduled := position(dependency.Key, producer.Node)
			if producer.Kind == "task" && scheduled && later > at && (replacements[producer.Key] || !producer.BasePresent) {
				result.BlockedCode, result.Blocker, result.Waves = "ROLLING_DEPENDENCY_CONFLICT", producer.Key, nil
				return result, nil
			}
		}
	}
	if surge {
		for i := range result.Waves {
			result.Waves[i].Surge = a.surgeWave(result.Waves[i], steps, byKey)
		}
	}
	return result, nil
}

// removedAhead lists what left the file and has to stop before the Task waves
// so that a Task which may run twice surges: without it, something nobody
// wants any more would stop that Task with itself. It holds the removed Tasks
// that such a Task's stop set contains, with everything that stops with them,
// all of which left the file too.
func (a Inventory) removedAhead(groups map[string][]string, gone map[string]bool, steps map[string]Step, changes map[string]Change) (map[string]bool, error) {
	ahead := map[string]bool{}
	for _, node := range mapKeys(groups) {
		for _, key := range groups[node] {
			if a.d.Claims[a.claim(key)].Step.Kind != "task" {
				continue
			}
			closure, err := a.retirementSelection([]string{key}, false)
			if err != nil {
				return nil, err
			}
			removed := map[string]bool{}
			for _, other := range mapKeys(closure) {
				if !gone[other] || a.d.Claims[a.claim(other)].Step.Kind != "task" {
					continue
				}
				with, err := a.retirementSelection([]string{other}, false)
				if err != nil {
					return nil, err
				}
				if !slices.ContainsFunc(mapKeys(with), func(k string) bool { return !gone[k] }) {
					maps.Copy(removed, with)
				}
			}
			if len(removed) == 0 {
				continue
			}
			rest := ReplacementWave{Node: node}
			for _, other := range mapKeys(closure) {
				if removed[other] {
					continue
				}
				if a.d.Claims[a.claim(other)].Step.Kind == "task" {
					rest.Tasks = append(rest.Tasks, other)
				}
				rest.Targets = append(rest.Targets, ObjectRef{Key: other})
			}
			if a.surgeWave(rest, steps, changes) {
				maps.Copy(ahead, removed)
			}
		}
	}
	return ahead, nil
}

// newTaskWaves says which wave starts a new Task, one no wave replaces: the
// first wave of its server that waits for it, else the server's last wave.
func newTaskWaves(waves []ReplacementWave, steps map[string]Step) func(key, node string) (int, bool) {
	needed, last := map[string]int{}, map[string]int{}
	for index, wave := range waves {
		last[wave.Node] = index
		for key := range neededSteps(wave.Tasks, steps) {
			if _, ok := needed[key]; !ok && steps[key].Node == wave.Node && !steps[key].BasePresent {
				needed[key] = index
			}
		}
	}
	return func(key, node string) (int, bool) {
		if at, ok := needed[key]; ok {
			return at, true
		}
		at, ok := last[node]
		return at, ok
	}
}

// waitsFor reports whether node comes after other by the edges of before,
// directly or through other nodes.
func waitsFor(before map[string][]string, node, other string) bool {
	seen, next := map[string]bool{}, slices.Clone(before[node])
	for len(next) != 0 {
		first := next[len(next)-1]
		next = next[:len(next)-1]
		if first == other {
			return true
		}
		if !seen[first] {
			seen[first] = true
			next = append(next, before[first]...)
		}
	}
	return false
}

// orderNodes keeps the given order except that a node comes after those it
// waits for. Nodes that wait for each other keep their order, and the plan is
// refused by the producer that would start later.
func orderNodes(nodes []string, before map[string][]string) []string {
	out := make([]string, 0, len(nodes))
	visiting := map[string]bool{}
	var add func(string)
	add = func(node string) {
		if visiting[node] || slices.Contains(out, node) {
			return
		}
		visiting[node] = true
		for _, first := range before[node] {
			if slices.Contains(nodes, first) {
				add(first)
			}
		}
		out = append(out, node)
	}
	for _, node := range nodes {
		add(node)
	}
	return out
}

// splitWave divides the stop-first wave of one node into the Tasks that may
// run twice for a while and the rest, and returns nil when they cannot stop
// apart: each part is closed under retirement on its own and the two cover
// the wave without overlapping. A node that gets a new Task is split only
// with split.added, and only when the first part does not wait for it, or
// surges and app-surge-needs starts it with that wave. seen holds the
// wave's keys and those of earlier waves. The part that another one's Task
// waits for goes first, else the surging one.
func (a Inventory) splitWave(b Blueprint, wave ReplacementWave, group []string, seen map[string]bool, steps map[string]Step, changes map[string]Change, split splitRule, earlier map[string]bool) ([]ReplacementWave, error) {
	added := slices.ContainsFunc(b.d.Steps, func(step Step) bool {
		return step.Kind == "task" && step.Node == wave.Node && !step.BasePresent
	})
	if added && !split.added {
		return nil, nil
	}
	whole := map[string]bool{}
	for _, ref := range wave.Targets {
		whole[ref.Key] = true
	}
	part := func(keys []string) (ReplacementWave, error) {
		out := ReplacementWave{Node: wave.Node, Tasks: []string{}, Targets: []ObjectRef{}}
		closure, err := a.retirementSelection(keys, false)
		if err != nil {
			return out, err
		}
		for _, key := range mapKeys(closure) {
			// A key of an earlier wave is not this node's to stop.
			if seen[key] && !whole[key] {
				continue
			}
			claim := a.d.Claims[a.claim(key)]
			if claim.Step.Kind == "task" {
				out.Tasks = append(out.Tasks, key)
			}
			out.Targets = append(out.Targets, ObjectRef{Key: key, Generation: claim.Result.Generation, Revision: claim.Result.Revision})
		}
		return out, nil
	}
	var surging, stopping []string
	for _, key := range group {
		alone, err := part([]string{key})
		if err != nil {
			return nil, err
		}
		if a.surgeWave(alone, steps, changes) {
			surging = append(surging, key)
		} else {
			stopping = append(stopping, key)
		}
	}
	if len(surging) == 0 || len(stopping) == 0 {
		return nil, nil
	}
	first, err := part(surging)
	if err != nil {
		return nil, err
	}
	second, err := part(stopping)
	if err != nil {
		return nil, err
	}
	if !a.surgeWave(first, steps, changes) || len(first.Targets)+len(second.Targets) != len(whole) {
		return nil, nil
	}
	inFirst := map[string]bool{}
	for _, ref := range first.Targets {
		if !whole[ref.Key] {
			return nil, nil
		}
		inFirst[ref.Key] = true
	}
	for _, ref := range second.Targets {
		if !whole[ref.Key] || inFirst[ref.Key] {
			return nil, nil
		}
	}
	waits := func(consumers, producers ReplacementWave) bool {
		return slices.ContainsFunc(consumers.Tasks, func(key string) bool {
			return slices.ContainsFunc(steps[key].Dependencies, func(d Dependency) bool { return slices.Contains(producers.Tasks, d.Key) })
		})
	}
	switch forward, back := waits(first, second), waits(second, first); {
	case forward && back:
		return nil, nil
	case forward:
		first, second = second, first
	}
	moves := func(w ReplacementWave) bool {
		return slices.ContainsFunc(w.Tasks, func(key string) bool { return earlier[key] })
	}
	if moves(second) && !moves(first) {
		first, second = second, first
	}
	// What the first part cannot start without: a new Task there runs beside
	// the originals of a surge only, and nothing on that way may be the
	// second part's to replace.
	if added {
		need := neededSteps(first.Tasks, steps)
		waitsForNew := false
		for key := range need {
			waitsForNew = waitsForNew || steps[key].Kind == "task" && steps[key].Node == wave.Node && !steps[key].BasePresent
		}
		if waitsForNew && (!split.needs || !a.surgeWave(first, steps, changes) || slices.ContainsFunc(second.Tasks, func(key string) bool { _, ok := need[key]; return ok })) {
			return nil, nil
		}
	}
	return []ReplacementWave{first, second}, nil
}

// neededSteps lists the steps that keys depend on or activate with, directly
// or through other steps.
func neededSteps(keys []string, steps map[string]Step) map[string]bool {
	out := map[string]bool{}
	queue := slices.Clone(keys)
	for len(queue) != 0 {
		step := steps[queue[0]]
		queue = queue[1:]
		for _, dependency := range slices.Concat(step.Dependencies, step.Activation) {
			if !out[dependency.Key] {
				out[dependency.Key] = true
				queue = append(queue, dependency.Key)
			}
		}
	}
	return out
}

// followedWaves gives, for each new Task that a listener serving a Task of a
// surge wave serves too, and for the new steps it needs, the first such wave
// (Execution.listenerAdds, on the plan).
func (a Inventory) followedWaves(waves []ReplacementWave, steps map[string]Step, changes map[string]Change) map[string]int {
	added := func(key string) bool {
		step, ok := steps[key]
		return ok && !step.BasePresent && a.claim(key) < 0
	}
	out := map[string]int{}
	for at, wave := range waves {
		if !a.surgeWave(wave, steps, changes) {
			continue
		}
		var keys []string
		for _, step := range steps {
			if step.Kind == "ingress" && slices.ContainsFunc(step.Identity, func(key string) bool { return slices.Contains(wave.Tasks, key) }) {
				for _, key := range step.Identity {
					if added(key) {
						keys = append(keys, key)
					}
				}
			}
		}
		for key := range neededSteps(keys, steps) {
			if added(key) {
				keys = append(keys, key)
			}
		}
		for _, key := range keys {
			if _, ok := out[key]; !ok && steps[key].Kind == "task" {
				out[key] = at
			}
		}
	}
	return out
}

// downSurge is a service none of whose originals is healthy: the first surge
// wave that replaces it, one of its Tasks there, and another surge wave of a
// listener that serves it.
type downSurge struct {
	task         string
	first, other int
}

// downSurges are those pairs over every listener of the plan.
func (a Inventory) downSurges(waves []ReplacementWave, steps map[string]Step, changes map[string]Change) []downSurge {
	e, exists := a.Execution()
	if !exists {
		return nil
	}
	service := func(key string) string {
		if parts := strings.Split(key, "/"); len(parts) > 4 {
			return parts[4]
		}
		return key
	}
	var out []downSurge
	for _, name := range mapKeys(steps) {
		listener := steps[name]
		if listener.Kind != "ingress" {
			continue
		}
		up := map[string]bool{}
		for _, key := range listener.Identity {
			at := a.claim(key)
			if at < 0 {
				continue
			}
			// Down is a report about the original itself: during a surge the
			// stage reports the new generation instead.
			i := e.index(key)
			up[service(key)] = up[service(key)] || i < 0 || e.d.Stages[i].Observation == nil || e.d.Stages[i].Observation.Generation != a.d.Claims[at].Result.Generation || e.d.Stages[i].Observation.Healthy
		}
		var surging []int
		first, task := map[string]int{}, map[string]string{}
		for at, wave := range waves {
			if !a.surgeWave(wave, steps, changes) {
				continue
			}
			served := false
			for _, key := range wave.Tasks {
				if !slices.Contains(listener.Identity, key) {
					continue
				}
				served = true
				name := service(key)
				if healthy, has := up[name]; has && !healthy {
					if _, seen := first[name]; !seen {
						first[name], task[name] = at, key
					}
				}
			}
			if served {
				surging = append(surging, at)
			}
		}
		for _, name := range mapKeys(first) {
			for _, other := range surging {
				if other != first[name] {
					out = append(out, downSurge{task[name], first[name], other})
				}
			}
		}
	}
	return out
}

// splitRule is what a plan may do with a node's stop-first wave: divide it
// (app-wave-split), also when the node gets a new Task
// (app-wave-split-added), which app-surge-needs (needs) can start early.
type splitRule struct{ on, added, needs, follows bool }

// targets reports whether a wave of the plan replaces key.
func (p ReplacementPlan) targets(key string) bool {
	return slices.ContainsFunc(p.Waves, func(w ReplacementWave) bool {
		return slices.ContainsFunc(w.Targets, func(ref ObjectRef) bool { return ref.Key == key })
	})
}

// split reports whether a node of the plan has two waves.
func (p ReplacementPlan) split() bool {
	nodes := map[string]bool{}
	for _, wave := range p.Waves {
		if wave.Node == "" {
			continue
		}
		if nodes[wave.Node] {
			return true
		}
		nodes[wave.Node] = true
	}
	return false
}
