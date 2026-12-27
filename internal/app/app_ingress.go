// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/desired"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
)

func managedIngressID(key string, generation uint64, spec ingress.Spec) string {
	return ingress.ManagedNativeID(key, generation, spec)
}

// ingressReady is the listener's Ready as its deploy sees it: a listener whose
// service list moves is not ready while the move is pending.
func ingressReady(spec ingress.Spec, observed ingress.Observation) bool {
	return observed.Ready && !(spec.ServiceSet && observed.Updating)
}

// waitingListenerReady is ready as the wave a listener waits for sees it: a
// service the plan no longer declares has its containers stopped by this
// deploy and does not count. Every other service still needs a healthy
// backend.
func waitingListenerReady(spec ingress.Spec, observed ingress.Observation, declares func(service string) bool) bool {
	for _, id := range observed.Unready {
		service, _, _ := strings.Cut(id, ":")
		if declares(service) {
			return false
		}
	}
	observed.Ready = observed.Serving
	return ingressReady(spec, observed)
}

// continuedNative is the native ID a listener whose service list moves carries
// on under, or "": the permit's native when it is not the identity the
// committed spec would start with (an ingress admitted before the list became
// a moving part, or one carried on across updates), nothing for a listener
// that starts with its own and for one whose list does not move.
func continuedNative(key string, generation uint64, committed ingress.Spec, native string) string {
	if !committed.ServiceSet || native == ingress.ManagedNativeID(key, generation, committed) {
		return ""
	}
	return native
}

func (r *Runtime) reconcileManagedIngress(v cluster.View, p control.ResourceProjection, apps control.Apps) (uint64, error) {
	// A node reports the backends of the tasks it owns whether or not it runs
	// an ingress itself: the gateway is another node, and a worker without the
	// ingress module is the usual owner.
	r.reportLiveBackends(v.State, p)
	if r.ingress == nil {
		return 0, nil
	}
	grantFailures := r.reconcileGrantInstances(v, p)
	var observedFloor uint64
	var failures error
	keys := map[string]bool{}
	for key, g := range p.Goals {
		if g.Ingress != nil && g.Goal.Owner == r.Identity.Public {
			keys[key] = true
		}
	}
	for _, key := range r.ingress.Keys() {
		if !clusterAppIngressKey(key) {
			keys[key] = true
		}
	}
	r.liveBackends.prune(keys)
	var forgotten []string
	for _, k := range r.ingress.RetiredKeys() {
		if _, committed := p.Goals[k]; !committed && !v.State.Object(k).Present {
			forgotten = append(forgotten, k)
		}
	}
	if err := r.ingress.Forget(forgotten); err != nil {
		failures = errors.Join(failures, err)
	}
	observed, err := holdEachIngressKey(desired.Sorted(keys), func(key string) (uint64, error) {
		return r.reconcileIngressKey(v, p, apps, key)
	})
	observedFloor = max(observedFloor, observed)
	failures = errors.Join(failures, err)
	return observedFloor, errors.Join(failures, grantFailures)
}

// The runtime includes fixed and followed service backends. These optional
// transition facts belong only to the original explicit replica identity set;
// fixed Task health and the complete listener's Ready remain separate facts.
func ingressReplicaFacts(goal deployment.GoalCommand, execution deployment.Execution, key string, observed ingress.Observation) (backends, drained []deployment.ObjectRef) {
	if observed.Ready {
		for _, backend := range observed.Backends {
			if slices.Contains(goal.Follow, backend.Task) {
				backends = append(backends, deployment.ObjectRef{Key: backend.Task, Generation: backend.Generation, Revision: backend.Revision})
			}
		}
	}
	for _, backend := range observed.DrainedBackends {
		if !slices.Contains(goal.Follow, backend.Task) {
			continue
		}
		task, exists := execution.Stage(backend.Task)
		if !exists {
			continue
		}
		var original state.Result
		switch {
		case task.Previous != nil && task.Previous.Result.Generation == backend.Generation:
			original = task.Previous.Result
		case task.Abandoned != nil && task.Abandoned.Result.Generation == backend.Generation:
			original = task.Abandoned.Result
		default:
			continue
		}
		drained = append(drained, deployment.ObjectRef{Key: backend.Task, Generation: original.Generation, Revision: original.Revision})
	}
	// A generation the listener no longer holds at all is drained too: the
	// listener names it as drained only while it still knows it, and the
	// retirement of its Task needs the proof for as long as it is open.
	if observed.Ready {
		for _, key := range goal.Follow {
			task, exists := execution.Stage(key)
			if !exists || slices.ContainsFunc(drained, func(r deployment.ObjectRef) bool { return r.Key == key }) {
				continue
			}
			if left, ok := leftGeneration(task, key, observed); ok {
				drained = append(drained, deployment.ObjectRef{Key: key, Generation: left.Generation, Revision: left.Revision})
			}
		}
	}
	// Tasks that left the plan have no stage: the Inventory names the original
	// the retirement stops, and the listener is done with it when it has
	// drained it or no longer holds it.
	for _, ref := range execution.LeftRoutes(key) {
		of := func(b ingress.BackendObservation) bool { return b.Task == ref.Key && b.Generation == ref.Generation }
		if slices.ContainsFunc(observed.DrainedBackends, of) || observed.Ready && !slices.ContainsFunc(observed.HeldBackends, of) {
			drained = append(drained, ref)
		}
	}
	slices.SortFunc(drained, func(a, b deployment.ObjectRef) int { return strings.Compare(a.Key, b.Key) })
	return backends, drained
}

// leftGeneration is the older generation of a Task that a ready listener has
// let go of for good, without it being named among the drained ones:
//   - a takeover keeps the newer generation as the original and leaves the
//     older one behind, which a listener may have dropped before this deploy.
//     It is named only while it is open (no Gone, no node cleanup) or a down
//     claimed it to retire it; a report names one generation per Task;
//   - a surge original that the listener dropped once it served the new
//     generation.
func leftGeneration(task deployment.StageRecord, key string, observed ingress.Observation) (state.Result, bool) {
	if task.Previous == nil {
		return state.Result{}, false
	}
	held := func(generation uint64) bool {
		return slices.ContainsFunc(observed.HeldBackends, func(b ingress.BackendObservation) bool {
			return b.Task == key && b.Generation == generation
		})
	}
	previous := task.Previous.Result
	if a := task.Abandoned; a != nil && a.Result.Generation < previous.Generation && len(a.Gone) == 0 && a.Cleanup == 0 {
		return a.Result, !held(a.Result.Generation)
	}
	serves := task.Result != nil && task.Result.Generation > previous.Generation &&
		slices.ContainsFunc(observed.Backends, func(b ingress.BackendObservation) bool {
			return b.Task == key && b.Generation == task.Result.Generation
		})
	return previous, serves && !held(previous.Generation)
}

func (d ingressDependencies) managedDependency(ctx context.Context, b ingress.BackendSpec) (string, uint64, bool, error) {
	if strings.HasPrefix(b.Task, deployment.ClusterAppPrefix) {
		return d.clusterAppDependency(ctx, b)
	}
	v, err := d.r.Engine().Read(ctx, false)
	if err != nil {
		return "", 0, false, err
	}
	p, err := d.r.controlPolicy.ReadProjection(v.State) // read-only below
	if err != nil {
		return "", 0, false, err
	}
	projected, ok := p.Goals[b.Task]
	if !ok || projected.Goal.Kind != "task" {
		return "", 0, false, fmt.Errorf("%w: backend Task goal missing", deployment.ErrInputs)
	}
	goal, original := projected.Goal, false
	if committed := v.State.Object(b.Task).Generation; committed != b.Generation {
		// A surge original still serving next to its new generation: its
		// own goal (addresses, dependencies) is the stage's Previous.
		if goal, original = d.surgeOriginalGoal(v, projected.Goal, b); !original {
			return "", 0, false, fmt.Errorf("%w: backend generation %d is neither the committed %d nor its serving surge original", deployment.ErrInputs, b.Generation, committed)
		}
	}
	g := struct{ Goal deployment.GoalCommand }{goal}
	var service deployment.ComposeService
	if json.Unmarshal(g.Goal.Config, &service) != nil {
		return "", 0, false, fmt.Errorf("%w: backend Task service config", deployment.ErrInputs)
	}
	for alias, a := range service.Networks {
		if b.Address.String() != a.IPv4 && b.Address.String() != a.IPv6 {
			continue
		}
		refKey := deployment.ResourceKey("network-ref", g.Goal.Tenant, g.Goal.App, alias+"/"+g.Goal.Node)
		if reference, exists := p.Goals[refKey]; exists {
			var ref deployment.NetworkReference
			current := deployment.ObjectRef{Key: refKey, Revision: v.State.Object(refKey).Revision, Generation: v.State.Object(refKey).Generation}
			// The original was bound to the reference it started with; the
			// reference may have moved on since (its own revision only).
			depends := slices.Contains(g.Goal.Dependencies, current) || original && slices.ContainsFunc(g.Goal.Dependencies, func(r deployment.ObjectRef) bool { return r.Key == refKey })
			if json.Unmarshal(reference.Goal.Config, &ref) != nil || !depends {
				return "", 0, false, fmt.Errorf("%w: Task generation %d does not depend on the current %s (generation %d revision %d)", deployment.ErrInputs, b.Generation, refKey, current.Generation, current.Revision)
			}
			name := ref.Namespace()
			if b.Network != name {
				continue
			}
			if _, err := deployment.ReferenceBridge(d.r.controlPolicy.Cluster, ref, v.State.SharedObjects()); err != nil {
				return "", 0, false, fmt.Errorf("reference %s source: %w", refKey, err)
			}
			if d.r.acceptsResourceOwner(ctx, g.Goal.Node, g.Goal.Owner) {
				return ref.Source.Key, ref.Source.Generation, true, nil
			}
			for key, row := range p.ManagedSources {
				if row.Tunnel != nil && d.r.acceptsResourceOwner(ctx, row.Network.Node, row.Network.Owner) && row.Tunnel.Network == b.Network && !row.Tunnel.Lifecycle.Drain {
					return key, v.State.Object(key).Generation, false, nil
				}
			}
			return "", 0, false, fmt.Errorf("%w: no undrained TUN source of network %s on this server", deployment.ErrInputs, b.Network)
		}
		if b.Network != g.Goal.Tenant+"/"+g.Goal.App+"/"+alias {
			continue
		}
		key := deployment.ResourceKey("bridge", g.Goal.Tenant, g.Goal.App, alias+"/"+g.Goal.Node)
		if d.r.acceptsResourceOwner(ctx, g.Goal.Node, g.Goal.Owner) {
			o := v.State.Object(key)
			depends := slices.Contains(g.Goal.Dependencies, deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision}) || original && slices.ContainsFunc(g.Goal.Dependencies, func(r deployment.ObjectRef) bool { return r.Key == key && r.Generation == o.Generation })
			if !o.Present || !depends {
				return "", 0, false, fmt.Errorf("%w: Task generation %d does not depend on the current %s (generation %d revision %d)", deployment.ErrInputs, b.Generation, key, o.Generation, o.Revision)
			}
			return key, o.Generation, true, nil
		}
		for key, t := range p.Goals {
			if t.Tunnel != nil && d.r.acceptsResourceOwner(ctx, t.Goal.Node, t.Goal.Owner) && t.Tunnel.Network == b.Network {
				return key, v.State.Object(key).Generation, false, nil
			}
		}
	}
	return "", 0, false, fmt.Errorf("%w: backend address %s is on none of the Task's networks as %s", deployment.ErrInputs, b.Address, b.Network)
}

// surgeOriginalGoal is the goal of the surge original that b names, when
// the app's execution still serves it (IngressBackendCommand).
func (d ingressDependencies) surgeOriginalGoal(v cluster.View, current deployment.GoalCommand, b ingress.BackendSpec) (deployment.GoalCommand, bool) {
	apps, err := d.r.controlPolicy.Apps(v.State)
	if err != nil {
		return deployment.GoalCommand{}, false
	}
	e, ok := apps.Execution(current.Tenant, current.App)
	if !ok {
		return deployment.GoalCommand{}, false
	}
	command, ok := e.IngressBackendCommand(deployment.ObjectRef{Key: b.Task, Generation: b.Generation, Revision: b.Revision})
	if !ok || command.Key != b.Task {
		return deployment.GoalCommand{}, false
	}
	var goal deployment.GoalCommand
	if json.Unmarshal([]byte(command.Value), &goal) != nil || goal.Kind != "task" || goal.Tenant != current.Tenant || goal.App != current.App || goal.Node != current.Node || goal.Owner != current.Owner || goal.Cluster != current.Cluster {
		return deployment.GoalCommand{}, false
	}
	return goal, true
}

// Select the exact committed dependency's local journal. The current Ingress
// permit remains the admission gate; an archived key only identifies the
// original Bridge/TUN pin and never authenticates a new command.
func (d ingressDependencies) dependencyOwner(ctx context.Context, key string, generation uint64) (*Runtime, error) {
	v, err := d.r.Engine().Read(ctx, false)
	if err != nil || !v.State.Object(key).Present || v.State.Object(key).Generation != generation {
		return nil, deployment.ErrInputs
	}
	p, err := d.r.controlPolicy.ReadProjection(v.State) // read-only below
	if err != nil {
		return nil, err
	}
	var node string
	var keyOwner [32]byte
	if goal, ok := p.Goals[key]; ok && (goal.Bridge != nil || goal.Tunnel != nil) {
		node, keyOwner = goal.Goal.Node, goal.Goal.Owner
	} else if source, ok := p.ManagedSources[key]; ok && (source.Bridge != nil || source.Tunnel != nil) {
		node, keyOwner = source.Network.Node, source.Network.Owner
	}
	if !d.r.acceptsResourceOwner(ctx, node, keyOwner) {
		return nil, deployment.ErrInputs
	}
	owner, found := d.r.nativeOwner(keyOwner)
	if !found {
		return nil, deployment.ErrInputs
	}
	return owner, nil
}

// holdEachIngressKey runs step for every key: one key's failure holds that
// key only (its reason is logged once per change), the other listeners, their
// reports and the managed network steps go on, and the failures come back
// joined with the highest floor any key reached.
func holdEachIngressKey(keys []string, step func(key string) (uint64, error)) (uint64, error) {
	var floor uint64
	var failures error
	for _, key := range keys {
		f, err := step(key)
		floor = max(floor, f)
		if err != nil {
			logsub.Changed(logsub.Ingress, "managed-ingress/"+key, "held: %v", err)
			failures = errors.Join(failures, err)
			continue
		}
		logsub.ClearChanged(logsub.Ingress, "managed-ingress/"+key)
	}
	return floor, failures
}

// ingressFacts sets what an ingress report states: whether it serves and which
// backends it holds and has drained. The requests in flight are not a fact:
// they change with every request, and a changed fact is a Raft write. The
// release check reads them from the listener itself (app_retirement.go), and
// Pins stays zero here.
func ingressFacts(o *deployment.Observation, observed ingress.Observation, backends, drained []deployment.ObjectRef) {
	o.Applied = observed.Started
	o.IngressBackends = backends
	o.IngressDrained = drained
}

// reconcileIngressKey is one listener's pass: its spec, permit, runtime and
// the observation reports of the apps waiting on it.
func (r *Runtime) reconcileIngressKey(v cluster.View, p control.ResourceProjection, apps control.Apps, key string) (uint64, error) {
	// held names what failed for this key.
	held := func(key, what string, err error) error {
		return fmt.Errorf("ingress %s: %s: %w", key, what, err)
	}
	var failures error
	o := v.State.Object(key)
	g, known := p.Goals[key]
	if !known || g.Ingress == nil {
		if o.Present {
			return 0, held(key, "its goal is gone or has no ingress spec but the object is still present", deployment.ErrInputs)
		}
		if err := r.ingress.Reconcile(r.ctx, key, o.Revision, o.Generation, nil); err != nil {
			return 0, held(key, "removing its listener failed", err)
		}
		return 0, nil
	}
	if g.Goal.Owner != r.Identity.Public {
		return 0, held(key, "its goal is owned by another node", deployment.ErrInputs)
	}
	spec := *g.Ingress
	// The permit and the native binding are bound to the committed spec;
	// what the listener serves from comes from the live reports.
	committed := spec
	if spec.DynamicBackends && r.liveBackendsActive() && !spec.Lifecycle.Drain {
		spec = r.liveSpec(key, p, spec)
	}
	native, err := r.ingressNativeBinding(v.State, apps, g.Goal, key, o, committed, true)
	if err != nil {
		return 0, held(key, "its native binding cannot be built", err)
	}
	old, err := r.ingress.Observe(key)
	// Original serving/retirement can be observed and settled after rights
	// are revoked. Every new/restarted listener still needs current quorum.
	if !spec.Lifecycle.Drain && (err != nil || !old.Ready || r.ingress.NeedsBackendUpdate(key, spec)) {
		raw, _ := json.Marshal(control.NativeRequest{Source: deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision}})
		reply, err := r.appCall(r.ctx, "app-native-permit", raw)
		if err != nil {
			// A refused permit (a retiring app) holds this key only: the
			// other keys, and this one's drain once its goal says so, go
			// on in the same pass.
			return 0, fmt.Errorf("ingress %s current native permit: %w", key, err)
		}
		permit, err := schema.Decode[control.NativePermit](reply.Data)
		if err != nil || permit.Kind != "ingress" || permit.Native != native || permit.Source != (deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision}) || permit.Owner != r.Identity.Public || permit.Spec != ingress.SpecDigest(committed) {
			return 0, held(key, fmt.Sprintf("the permit does not match (decode=%v kind=%q native=%t source=%t owner=%t spec=%t)", err, permit.Kind, permit.Native == native, permit.Source == (deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision}), permit.Owner == r.Identity.Public, permit.Spec == ingress.SpecDigest(committed)), deployment.ErrInputs)
		}
	}
	// A listener whose service list moves keeps the identity it was admitted
	// under: the control's permit named that native from the applied claim,
	// and the manager checks it against the record it keeps.
	spec.Continues = continuedNative(key, o.Generation, committed, native)
	if err = r.ingress.Reconcile(r.ctx, key, o.Revision, o.Generation, &spec); err != nil {
		failures = errors.Join(failures, fmt.Errorf("ingress %s runtime reconcile: %w", key, err))
		// Serving with some backends still to acquire (their path is
		// not open yet): bind and report what serves, retry the rest.
		if !errors.Is(err, ingress.ErrBackendsPending) {
			return 0, failures
		}
	}
	if !spec.Lifecycle.Drain {
		if err = r.ingress.BindNative(key, o.Generation, native); err != nil {
			return 0, held(key, "its native binding cannot be stored", err)
		}
	}
	observed, err := r.ingress.Observe(key)
	if err != nil {
		return 0, held(key, "its listener cannot be observed", err)
	}
	if !observed.Ready && !spec.DynamicBackends {
		return 0, failures
	}
	// A listener whose service list moves is not Healthy for its deploy until
	// the move is done: the joining service's backends are acquired and every
	// request pinned to a leaving service has ended. The deploy, and a
	// retirement of the leaving service's Tasks, waits on that.
	ready := ingressReady(spec, observed)
	if spec.ServiceSet && observed.Updating {
		logsub.Changed(logsub.Ingress, "service-set/"+key, "ingress %s waits for its service list to settle: %d request(s) still run on it", key, observed.Requests)
	} else {
		logsub.ClearChanged(logsub.Ingress, "service-set/"+key)
	}
	for _, app := range apps.Records() {
		e, ok := apps.Execution(app.Tenant, app.App)
		if !ok {
			continue
		}
		stage, ok := e.Stage(key)
		// A listener that waits for its wave reports as the committed one:
		// the wave goes on only once it has drained the originals.
		kept, waiting := stage.ListenerSource()
		if waiting {
			stage = kept
		}
		if !ok || stage.Command == nil || stage.Result == nil || stage.Result.Code != state.Applied {
			continue
		}
		// The listener that waits still lists what the deploy removes.
		ready, seen := ready, observed
		if waiting && !ready && waitingListenerReady(spec, observed, e.Blueprint().DeclaresService) {
			ready, seen.Ready = true, true
		}
		backends, drained := ingressReplicaFacts(g.Goal, e, key, seen)
		// A Task whose new step is not applied yet still serves; it is
		// reported once this execution has its result (E4 install test
		// 2026-12-07: naming it was refused, the refusal stopped the
		// pass, and the Task never moved).
		backends = slices.DeleteFunc(backends, func(ref deployment.ObjectRef) bool { return !e.IngressBackendCurrent(ref) })
		if waiting {
			// The committed listener also routes to services the plan no
			// longer has; the new step does not hear about those.
			backends, drained = ownRoutes(e, key, backends), ownRoutes(e, key, drained)
		}
		if r.freshAppEvidence(stage, native, observed.Started, ready) && slices.Equal(stage.Observation.IngressBackends, backends) && slices.Equal(stage.Observation.IngressDrained, drained) {
			continue
		}
		observation, err := r.appObservation(app, stage, native, ready)
		if err != nil {
			return 0, held(key, "its observation cannot be built", err)
		}
		ingressFacts(&observation, observed, backends, drained)
		observation.Signature = ed25519.Sign(r.Identity.Private, deployment.ObservationBytes(observation))
		index, err := r.sendAppProgressAt(r.ctx, r.newAppProgress(v, app, "observe", key, &observation))
		if err != nil {
			// A refused report holds this listener only: the other
			// keys, and the Tasks it waits for, go on in the same pass.
			return 0, errors.Join(failures, err)
		}
		return index, failures
	}
	return 0, failures

}

// ownRoutes drops the refs of services that the listener step key of e does
// not route to.
func ownRoutes(e deployment.Execution, key string, refs []deployment.ObjectRef) []deployment.ObjectRef {
	routes := e.ListenerRoutes(key)
	return slices.DeleteFunc(refs, func(ref deployment.ObjectRef) bool { return !slices.Contains(routes, ref.Key) })
}
