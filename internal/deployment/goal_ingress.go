// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/netip"
	"slices"
	"strconv"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/network"
)

func (r IngressRuntime) spec() ingress.Spec {
	return ingress.Spec{MaxRequests: r.MaxRequests, MaxConnections: r.MaxConnections, MaxHeaderBytes: r.MaxHeaderBytes, MaxBodyBytes: r.MaxBodyBytes, BufferBytes: r.BufferBytes, RequestTimeoutMS: r.RequestTimeoutMS, DialTimeoutMS: r.DialTimeoutMS, ResponseHeaderTimeoutMS: r.ResponseHeaderTimeoutMS, HealthIntervalMS: r.HealthIntervalMS}
}
func (r IngressRuntime) validate() error { return ingress.ValidateLimits(r.spec()) }

func ingressNetwork(i IngressDeclaration, s ComposeService) (string, error) {
	if i.Backend.Network != "" {
		if _, ok := s.Networks[i.Backend.Network]; !ok {
			return "", ErrInputs
		}
		return i.Backend.Network, nil
	}
	if len(s.Networks) != 1 {
		return "", inputError("INGRESS_NETWORK_REQUIRED", i.Backend.Service)
	}
	for alias := range s.Networks {
		return alias, nil
	}
	return "", ErrInputs
}

// ResolveIngress binds the immutable original listener demand to the exact
// committed Task and native network sources. It performs no health/native IO.
func ResolveIngress(cluster [32]byte, key string, o state.Object, objects map[string]state.Object) (ingress.Spec, error) {
	return resolveIngress(cluster, key, o, objects, nil)
}

// ResolveIngressSurge is ResolveIngress for a listener of an app whose
// rollout is e. While a surge runs a followed Task twice, the original
// generation alone is its backend until the new one is healthy
// (Execution.SurgeWindow). From then on the new generation serves and the
// original stays as a draining backend of the same ID, so the listener
// drains it (IngressDrained) before the wave stops it. A listener that has
// drained the original never goes back to it.
func ResolveIngressSurge(cluster [32]byte, key string, o state.Object, objects map[string]state.Object, e Execution) (ingress.Spec, error) {
	return resolveIngress(cluster, key, o, objects, func(task string) (surgeBackend, bool) {
		if i := e.index(task); i >= 0 {
			if left, ok := e.older(i); ok {
				return surgeBackend{Object: state.Object{Present: true, Value: left.Command.Value, Generation: left.Result.Generation, Revision: left.Result.Revision}}, true
			}
		}
		return e.surgeOriginal(key, task)
	})
}

// surgeBackend is the original generation of a Task that a surge runs next to
// its new generation, as the object it was committed as. Serving is true
// while a listener must still send to it: the new generation is not healthy
// yet and the listener has not switched to it. Window is Execution.SurgeWindow.
type surgeBackend struct {
	Object          state.Object
	Serving, Window bool
}

func (e Execution) surgeOriginal(key, task string) (surgeBackend, bool) {
	i := e.index(task)
	if i < 0 || !e.surgeTask(i) {
		return surgeBackend{}, false
	}
	stage := e.d.Stages[i]
	previous := stage.Previous
	if previous.Command.Key != task {
		return surgeBackend{}, false
	}
	_, window := e.SurgeWindow(task)
	object := state.Object{Present: true, Value: previous.Command.Value, Generation: previous.Result.Generation, Revision: previous.Result.Revision}
	return surgeBackend{Object: object, Serving: !window && !e.surgeSwitched(key, i), Window: window}, true
}

// surgeSwitched says whether the listener under key already reported serving
// the new generation of Task stage i, or having drained its original.
func (e Execution) surgeSwitched(key string, i int) bool {
	at := e.index(key)
	if at < 0 || e.d.Stages[at].Observation == nil {
		return false
	}
	o, stage := e.d.Stages[at].Observation, e.d.Stages[i]
	original := stage.Previous.Result
	return slices.Contains(o.IngressDrained, ObjectRef{Key: stage.Key, Generation: original.Generation, Revision: original.Revision}) ||
		stage.Result != nil && stage.Result.Generation > original.Generation && slices.Contains(o.IngressBackends, ObjectRef{Key: stage.Key, Generation: stage.Result.Generation, Revision: stage.Result.Revision})
}

func resolveIngress(cluster [32]byte, key string, o state.Object, objects map[string]state.Object, surge func(string) (surgeBackend, bool)) (ingress.Spec, error) {
	g, err := DecodeGoalResources(cluster, key, o)
	if err != nil || g.Goal.Kind != "ingress" || !IngressStepKey(key, g.Goal.Tenant, g.Goal.App, g.Goal.Node) {
		return ingress.Spec{}, ErrInputs
	}
	goal := g.Goal
	var i IngressDeclaration
	if json.Unmarshal(goal.Config, &i) != nil || i.Node != goal.Node || i.Runtime.validate() != nil {
		return ingress.Spec{}, ErrInputs
	}
	refs := map[string]state.Object{}
	for _, ref := range goal.Dependencies {
		v, exists := objects[ref.Key]
		if !exists || !v.Present || v.Generation != ref.Generation || v.Revision != ref.Revision {
			return ingress.Spec{}, ErrInputs
		}
		if _, exists := refs[ref.Key]; exists {
			return ingress.Spec{}, ErrInputs
		}
		refs[ref.Key] = v
	}
	for _, taskKey := range goal.Follow {
		if _, duplicate := refs[taskKey]; duplicate {
			return ingress.Spec{}, ErrInputs
		}
		if current, present := objects[taskKey]; present && current.Present {
			refs[taskKey] = current
		}
	}
	// Only committed Task dependencies of the declared services become backends.
	// The exact union of their network dependencies is checked below; an extra
	// source cannot be smuggled into the listener's accepted binding.
	var taskKeys []string
	for key, object := range refs {
		dependency, err := DecodeGoalResources(cluster, key, object)
		if err != nil {
			return ingress.Spec{}, ErrInputs
		}
		if dependency.Goal.Kind == "task" {
			taskKeys = append(taskKeys, key)
		}
	}
	if len(taskKeys) == 0 && len(goal.Follow) == 0 || len(taskKeys) > 1024 {
		return ingress.Spec{}, ErrInputs
	}
	slices.Sort(taskKeys)
	expected := map[string]bool{}
	if len(goal.Follow) != 0 {
		// Every fixed network source remains a lifetime pin, including a
		// temporarily absent backend's source. Task identities follow only
		// their own currently committed generation within this exact app.
		for _, ref := range goal.Dependencies {
			dependency, err := DecodeGoalResources(cluster, ref.Key, refs[ref.Key])
			if err != nil {
				return ingress.Spec{}, ErrInputs
			}
			if dependency.Goal.Kind == "task" {
				// A Task an older goal pins (written before singletons were
				// followed) stays an exact fixed reference. The route below
				// must consume this task before it enters the expected set.
				continue
			}
			if dependency.Goal.Kind != "bridge" && dependency.Goal.Kind != "tunnel" && dependency.Goal.Kind != "network-ref" {
				return ingress.Spec{}, ErrInputs
			}
			expected[ref.Key] = true
		}
	}
	s := i.Runtime.spec()
	s.Schema = 1
	s.ViaGrant = i.ViaGrant
	s.DynamicBackends = len(goal.Follow) != 0
	s.ServiceSet = goal.ServiceSet && s.DynamicBackends
	if s.DynamicBackends {
		s.BindingRevision = o.Revision
		for _, object := range refs {
			s.BindingRevision = max(s.BindingRevision, object.Revision)
		}
	}
	s.Owner = engine.Owner(cluster, goal.Owner)
	s.Tenant, s.App = goal.Tenant, goal.App
	// The Spec is the app's backend pool: one Service per (service, port)
	// its ingress lines name. The ingress tree's Auto slots route to them
	// by Source; the Spec carries no listener or route.
	served := map[ingress.ServiceSource]bool{}
	for _, route := range IngressRoutes(i) {
		source := ingress.ServiceSource{Service: route.Service, Port: route.Port}
		if served[source] {
			continue
		}
		served[source] = true
		declaration := ingressForRoute(i, route)
		serviceID := route.Service
		if len(i.Routes) > 0 {
			serviceID = route.Service + ":" + strconv.Itoa(int(route.Port))
		}
		var backends []ingress.BackendSpec
		for _, taskKey := range taskKeys {
			resource, e := DecodeGoalResources(cluster, taskKey, refs[taskKey])
			if e != nil {
				return ingress.Spec{}, e
			}
			var task ComposeService
			if json.Unmarshal(resource.Goal.Config, &task) != nil {
				return ingress.Spec{}, ErrInputs
			}
			instance, e := TaskInstanceForKey(goal.Tenant, goal.App, taskKey, task)
			if e != nil {
				return ingress.Spec{}, e
			}
			if instance.Service != route.Service {
				continue
			}
			backend, e := resolveIngressBackend(cluster, goal, declaration, taskKey, refs, objects, expected)
			if e != nil {
				return ingress.Spec{}, e
			}
			if s.DynamicBackends {
				// A mixed fixed/followed snapshot carries each actual source
				// revision. Fixed tasks still passed their exact dependency
				// check above and never enter the Follow set.
				backend.Revision = refs[taskKey].Revision
			}
			if len(i.Routes) > 0 {
				backend.ID = serviceID + "/" + backend.ID
			}
			backends = append(backends, backend)
			if surge == nil || !slices.Contains(goal.Follow, taskKey) {
				continue
			}
			original, ok := surge(taskKey)
			if !ok || original.Object.Generation >= refs[taskKey].Generation {
				continue
			}
			// The original is resolved as it was committed, against the
			// same networks (a surge keeps the Task's server and owner). It
			// checks nothing into the expected set: the current generation
			// already did.
			held := maps.Clone(refs)
			held[taskKey] = original.Object
			old, e := resolveIngressBackend(cluster, goal, declaration, taskKey, held, objects, map[string]bool{})
			if e != nil {
				if original.Window {
					return ingress.Spec{}, e
				}
				continue
			}
			old.ID, old.Draining = backend.ID, !original.Serving
			if original.Serving {
				old.Revision = original.Object.Revision
				backends[len(backends)-1] = old
				continue
			}
			backends = append(backends, old)
		}
		s.Services = append(s.Services, ingress.Service{ID: serviceID, Backends: backends, Source: &source})
	}
	if len(expected) != len(refs) {
		return ingress.Spec{}, ErrInputs
	}
	if goal.Lifecycle != nil {
		s.Lifecycle = *goal.Lifecycle
		s.Lifecycle.Proof = append([]byte(nil), goal.Lifecycle.Proof...)
	}
	raw, _ := json.Marshal(s)
	return ingress.DecodeSpec(string(raw))
}

func resolveIngressBackend(cluster [32]byte, goal GoalCommand, i IngressDeclaration, taskKey string, refs, objects map[string]state.Object, expected map[string]bool) (ingress.BackendSpec, error) {
	task, err := DecodeGoalResources(cluster, taskKey, refs[taskKey])
	following := slices.Contains(goal.Follow, taskKey)
	if err != nil || task.Goal.Kind != "task" || task.Goal.Tenant != goal.Tenant || task.Goal.App != goal.App || task.Goal.Deployment != goal.Deployment || !following && task.Goal.Lifecycle != nil && task.Goal.Lifecycle.Drain {
		return ingress.BackendSpec{}, ErrInputs
	}
	var service ComposeService
	if json.Unmarshal(task.Goal.Config, &service) != nil || service.Sfc.Node != task.Goal.Node {
		return ingress.BackendSpec{}, ErrInputs
	}
	instance, err := TaskInstanceForKey(goal.Tenant, goal.App, taskKey, service)
	if err != nil || instance.Service != i.Backend.Service {
		return ingress.BackendSpec{}, ErrInputs
	}
	expected[taskKey] = true
	alias, err := ingressNetwork(i, service)
	if err != nil {
		return ingress.BackendSpec{}, err
	}
	address := service.Networks[alias].IPv4
	if address == "" {
		address = service.Networks[alias].IPv6
	}
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return ingress.BackendSpec{}, err
	}
	material, err := ResolveTaskNetwork(cluster, task.Goal, alias, objects)
	if err != nil {
		return ingress.BackendSpec{}, err
	}
	native, borrowed := material.Bridge, material.Reference
	contained := false
	for _, pool := range native.Pools {
		contained = contained || pool.Prefix.Contains(ip) && ip != pool.Gateway
	}
	if !contained {
		return ingress.BackendSpec{}, ErrInputs
	}
	name := goal.Tenant + "/" + goal.App + "/" + alias
	if i.ViaGrant {
		// An ingress-only gateway node (the plan marked the step under
		// app-gateway-backend-grant) is no member of the network: it has no
		// network reference or tunnel of its own, and reaches the backend
		// through the task node's grant. Only the task's own side is
		// resolved above (ResolveTaskNetwork); the pins this step lists are
		// the task's sources.
		if task.Goal.Node == goal.Node {
			return ingress.BackendSpec{}, ErrInputs
		}
		if borrowed != nil {
			name = borrowed.Namespace()
		}
		if _, pinned := refs[material.Source.Key]; pinned {
			expected[material.Source.Key] = true
		}
	} else if borrowed != nil {
		name = borrowed.Namespace()
		localKey := ResourceKey("network-ref", goal.Tenant, goal.App, alias+"/"+goal.Node)
		expected[localKey] = true
		localGoal, err := DecodeGoalResources(cluster, localKey, refs[localKey])
		var local NetworkReference
		if err != nil || localGoal.Goal.Kind != "network-ref" || !sameNodeGoalOwner(cluster, goal, localGoal.Goal) || localGoal.Goal.Lifecycle != nil && localGoal.Goal.Lifecycle.Drain || json.Unmarshal(localGoal.Goal.Config, &local) != nil || local.Tenant != goal.Tenant || local.Node != goal.Node || local.Owner != localGoal.Goal.Owner || local.ManagedName != borrowed.ManagedName || local.PacketNetwork != borrowed.PacketNetwork {
			return ingress.BackendSpec{}, ErrInputs
		}
		if _, err = ReferenceBridge(cluster, local, objects); err != nil {
			return ingress.BackendSpec{}, err
		}
		if task.Goal.Node == goal.Node {
			if local.Source != borrowed.Source || !sameNodeGoalOwner(cluster, goal, task.Goal) {
				return ingress.BackendSpec{}, ErrInputs
			}
		} else {
			if borrowed.PacketNetwork == "" || len(local.Routes) == 0 || len(borrowed.Routes) == 0 {
				return ingress.BackendSpec{}, ErrInputs
			}
			for _, ref := range []NetworkReference{local, *borrowed} {
				tun, frozen := ref.LocalTunnel()
				tunKey := tun.Key
				t, err := network.DecodeTunnel(objects[tunKey].Value)
				if !frozen || err != nil || t.Network != name || t.Owner != engine.Owner(cluster, ref.Owner) || t.Lifecycle.Drain {
					return ingress.BackendSpec{}, ErrInputs
				}
			}
		}
	} else if task.Goal.Node != goal.Node {
		for _, node := range []string{goal.Node, task.Goal.Node} {
			tk := ResourceKey("tunnel", goal.Tenant, goal.App, alias+"/"+node)
			expected[tk] = true
			t, err := ResolveTunnel(cluster, tk, refs[tk], objects)
			if err != nil || t.Network != name || t.Lifecycle.Drain {
				return ingress.BackendSpec{}, ErrInputs
			}
			wantOwner := task.Goal.Owner
			if node == goal.Node {
				wantOwner = goal.Owner
			}
			if t.Owner != engine.Owner(cluster, wantOwner) {
				return ingress.BackendSpec{}, ErrInputs
			}
		}
	} else if !sameNodeGoalOwner(cluster, goal, task.Goal) {
		return ingress.BackendSpec{}, ErrInputs
	}
	id := i.Backend.Service
	if instance.Ordinal != 0 {
		digest := sha256.Sum256([]byte(taskKey))
		id = "task-" + hex.EncodeToString(digest[:])
	}
	backend := ingress.BackendSpec{ID: id, Task: taskKey, Generation: refs[taskKey].Generation, Network: name, Address: ip, Port: i.Backend.Port, Weight: 1, Capacity: i.Runtime.MaxRequests, HealthPath: i.Backend.HealthPath, Node: task.Goal.Node, Labels: service.Labels, Version: service.Labels["version"]}
	if following {
		backend.Revision = refs[taskKey].Revision
		backend.Draining = task.Goal.Lifecycle != nil && task.Goal.Lifecycle.Drain
	}
	return backend, nil
}
