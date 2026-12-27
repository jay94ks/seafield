// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
)

func TestIngressGoalBindsOriginalTaskNetworkAndRemoteLifetime(t *testing.T) {
	f := makeFixture(t)
	c := smallCompose(t)
	i := &IngressDeclaration{Node: srvB, Host: "app.test", Listeners: []ListenerDeclaration{{Address: "192.0.2.12:8080"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}}
	i.Backend.Service = "web"
	i.Backend.Port = 8080
	i.Backend.HealthPath = "/readyz"
	c.Sfc.Ingress = i
	b, err := Compile(c, f.c, contextFor(t, f))
	if err != nil {
		t.Fatal(err)
	}
	objects := map[string]state.Object{}
	for n, step := range b.Steps() {
		objects[step.Key] = state.Object{Present: true, Generation: uint64(n + 10), Revision: uint64(n + 10)}
	}
	for _, step := range b.Steps() {
		g := GoalCommand{Schema: 1, Cluster: b.d.Cluster, Tenant: b.d.Tenant, App: b.d.App, Deployment: b.d.Deployment, Kind: step.Kind, Node: step.Node, Owner: step.Owner, Config: step.Goal}
		for _, dep := range step.Dependencies {
			v := objects[dep.Key]
			g.Dependencies = append(g.Dependencies, ObjectRef{Key: dep.Key, Generation: v.Generation, Revision: v.Revision})
		}
		v := objects[step.Key]
		raw, _ := json.Marshal(g)
		v.Value = string(raw)
		objects[step.Key] = v
	}
	key := ResourceKey("ingress", b.d.Tenant, b.d.App, "http")
	o := objects[key]
	spec, err := ResolveIngress(b.d.Cluster, key, o, objects)
	if err != nil || spec.Services[0].Backends[0].Task != ResourceKey("task", b.d.Tenant, b.d.App, "web") || spec.Services[0].Backends[0].Network != "tenant/php-mysql/app" || len(spec.Listeners) != 0 || len(spec.Routes) != 0 || spec.MaxRequests != 2 {
		t.Fatal("original remote spec", err)
	}
	var original GoalCommand
	_ = json.Unmarshal([]byte(o.Value), &original)
	if len(original.Dependencies) != 3 {
		t.Fatal("remote TUNs are not lifetime dependencies")
	}
	for _, mutate := range []func(*GoalCommand){func(g *GoalCommand) { g.Dependencies[0].Revision++ }, func(g *GoalCommand) { g.Dependencies = g.Dependencies[:1] }, func(g *GoalCommand) { g.Tenant = "foreign" }, func(g *GoalCommand) { g.Owner = [32]byte{99} }, func(g *GoalCommand) {
		var i IngressDeclaration
		_ = json.Unmarshal(g.Config, &i)
		i.Backend.Network = "foreign"
		g.Config, _ = json.Marshal(i)
	}} {
		g := original
		g.Dependencies = slices.Clone(original.Dependencies)
		mutate(&g)
		bad := o
		raw, _ := json.Marshal(g)
		bad.Value = string(raw)
		if _, err := ResolveIngress(b.d.Cluster, key, bad, objects); err == nil {
			t.Fatal("accepted foreign/stale/partial ingress source")
		}
	}
	bad := maps.Clone(objects)
	task := bad[spec.Services[0].Backends[0].Task]
	var g GoalCommand
	_ = json.Unmarshal([]byte(task.Value), &g)
	g.Dependencies[0].Revision++
	raw, _ := json.Marshal(g)
	task.Value = string(raw)
	bad[spec.Services[0].Backends[0].Task] = task
	if _, err := ResolveIngress(b.d.Cluster, key, o, bad); err == nil {
		t.Fatal("stale task network source accepted")
	}
	c.Sfc.Ingress.Runtime = IngressRuntime{}
	if _, err := Compile(c, f.c, contextFor(t, f)); err == nil {
		t.Fatal("empty runtime demand was granted")
	}
}

func TestMultipleIngressRoutesConsumeFixedSingletonAndFollowedReplicas(t *testing.T) {
	f, c, ctx := replicaFixture(t)
	i := &IngressDeclaration{Node: srvA, Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}, Routes: []IngressRouteDeclaration{{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz"}, {ID: "db", Host: "app.test", Path: "/db", Service: "db", Network: "app", Port: 3306, HealthPath: "/"}}}
	c.Sfc.Ingress = i
	b, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	objects := frozenManagedGoals(t, b, ctx.Current)
	key := ResourceKey("ingress", "tenant", "php-mysql", "http")
	spec, err := ResolveIngress(f.cluster, key, objects[key], objects)
	if err != nil || len(spec.Services) != 2 || len(spec.Services[0].Backends) != 2 || len(spec.Services[1].Backends) != 1 {
		t.Fatal("mixed fixed/followed backend union rejected", spec, err)
	}
	fixed := spec.Services[1].Backends[0]
	if fixed.Revision != objects[fixed.Task].Revision || fixed.Revision < fixed.Generation {
		t.Fatal("fixed backend lost its accepted source revision in the dynamic snapshot")
	}
	if spec.Services[0].Backends[0].ID == spec.Services[1].Backends[0].ID {
		t.Fatal("route-specific durable leases share an identity")
	}
	var command GoalCommand
	json.Unmarshal([]byte(objects[key].Value), &command)
	singletonKey := spec.Services[1].Backends[0].Task
	if len(command.Follow) != 3 || !slices.Contains(command.Follow, singletonKey) || slices.ContainsFunc(command.Dependencies, func(ref ObjectRef) bool { return ref.Key == singletonKey }) {
		t.Fatal("the singleton backend is not followed like the replicas", command)
	}
	// A new generation of the singleton (its replacement) keeps the
	// listener: it follows the Task's current object.
	changed := maps.Clone(objects)
	singleton := changed[singletonKey]
	singleton.Revision++
	changed[singletonKey] = singleton
	if again, err := ResolveIngress(f.cluster, key, objects[key], changed); err != nil || again.Services[1].Backends[0].Revision != singleton.Revision {
		t.Fatal("singleton did not follow its new revision", err)
	}
	// A listener goal written before singletons were followed pins the
	// singleton's exact revision and still resolves; another revision of
	// it is refused.
	older := command
	older.Follow = slices.DeleteFunc(slices.Clone(command.Follow), func(k string) bool { return k == singletonKey })
	older.Dependencies = append(slices.Clone(command.Dependencies), ObjectRef{Key: singletonKey, Revision: objects[singletonKey].Revision, Generation: objects[singletonKey].Generation})
	slices.SortFunc(older.Dependencies, func(a, b ObjectRef) int { return strings.Compare(a.Key, b.Key) })
	raw, _ := json.Marshal(older)
	pinned := objects[key]
	pinned.Value = string(raw)
	if _, err := ResolveIngress(f.cluster, key, pinned, objects); err != nil {
		t.Fatal("an older pinned listener goal no longer resolves", err)
	}
	if _, err := ResolveIngress(f.cluster, key, pinned, changed); err == nil {
		t.Fatal("a pinned singleton silently followed an unaccepted revision")
	}
}

// During a surge window the listener keeps the original generation of a
// followed Task as a draining backend of the same ID next to the new one.
func TestSurgeKeepsOriginalAsDrainingBackend(t *testing.T) {
	f, c, ctx := replicaFixture(t)
	c.Sfc.Ingress = &IngressDeclaration{Node: srvA, Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}, Routes: []IngressRouteDeclaration{{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz"}}}
	b, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	objects := frozenManagedGoals(t, b, ctx.Current)
	key := ResourceKey("ingress", "tenant", "php-mysql", "http")
	plain, err := ResolveIngress(f.cluster, key, objects[key], objects)
	if err != nil || len(plain.Services) != 1 || len(plain.Services[0].Backends) != 2 {
		t.Fatal(plain, err)
	}
	surged := plain.Services[0].Backends[0]
	// The new generation is committed; the original was one generation older.
	current := objects[surged.Task]
	current.Generation, current.Revision = current.Revision+1, current.Revision+1
	changed := maps.Clone(objects)
	changed[surged.Task] = current
	original := objects[surged.Task]
	spec, err := resolveIngress(f.cluster, key, objects[key], changed, func(task string) (surgeBackend, bool) {
		return surgeBackend{Object: original, Window: true}, task == surged.Task
	})
	if err != nil || len(spec.Services[0].Backends) != 3 {
		t.Fatal("surge original not added", spec, err)
	}
	var fresh, old *ingress.BackendSpec
	for at := range spec.Services[0].Backends {
		b := &spec.Services[0].Backends[at]
		if b.Task == surged.Task && b.Generation == current.Generation {
			fresh = b
		}
		if b.Task == surged.Task && b.Generation == original.Generation {
			old = b
		}
	}
	if fresh == nil || old == nil || fresh.Draining || !old.Draining || old.ID != fresh.ID || old.Revision != original.Revision {
		t.Fatal("surge generations", fresh, old)
	}
	// Without a window, or for an original not older, nothing is added.
	if spec, err := resolveIngress(f.cluster, key, objects[key], changed, func(string) (surgeBackend, bool) { return surgeBackend{}, false }); err != nil || len(spec.Services[0].Backends) != 2 {
		t.Fatal("backend added outside a surge window", err)
	}
	if spec, err := resolveIngress(f.cluster, key, objects[key], objects, func(task string) (surgeBackend, bool) {
		return surgeBackend{Object: original, Window: true}, task == surged.Task
	}); err != nil || len(spec.Services[0].Backends) != 2 {
		t.Fatal("same generation added twice", err)
	}
	// Until the new generation is healthy the original alone serves.
	spec, err = resolveIngress(f.cluster, key, objects[key], changed, func(task string) (surgeBackend, bool) {
		return surgeBackend{Object: original, Serving: true}, task == surged.Task
	})
	if err != nil || len(spec.Services[0].Backends) != 2 {
		t.Fatal("serving original", spec, err)
	}
	for _, b := range spec.Services[0].Backends {
		if b.Task == surged.Task && (b.Generation != original.Generation || b.Revision != original.Revision || b.Draining || b.ID != surged.ID) {
			t.Fatal("the original must serve alone", b)
		}
	}
}

// The lines of one app may name different servers: each server gets its own
// listener step with only its lines, the first line's server keeps "http",
// and the tree's Auto slots join them (INGRESS_NODE_MIXED is gone).
func TestIngressLinesOnTwoServersRunTwoListeners(t *testing.T) {
	f, c, ctx := replicaFixture(t)
	runtime := IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}
	c.Sfc.Ingress = &IngressDeclaration{Node: srvA, Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: runtime, Routes: []IngressRouteDeclaration{
		{ID: "web", Host: "app.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz", Node: srvA},
		{ID: "db", Host: "db.test", Path: "/", Service: "db", Network: "app", Port: 3306, HealthPath: "/", Node: srvB},
	}}
	b, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	first, second := ResourceKey("ingress", "tenant", "php-mysql", "http"), ResourceKey("ingress", "tenant", "php-mysql", "http/"+srvB)
	steps := map[string]Step{}
	for _, s := range b.Steps() {
		if s.Kind == "ingress" {
			steps[s.Key] = s
		}
	}
	if len(steps) != 2 || steps[first].Node != srvA || steps[second].Node != srvB {
		t.Fatal("one listener per server", steps)
	}
	for key, host := range map[string]string{first: "app.test", second: "db.test"} {
		var d IngressDeclaration
		if json.Unmarshal(steps[key].Goal, &d) != nil || d.Node != steps[key].Node || len(d.Routes) != 1 || d.Routes[0].Host != host {
			t.Fatal("a listener holds another server's lines", key, d)
		}
	}
	slots, err := b.IngressAutoSlots("", true)
	if err != nil || len(slots) != 2 {
		t.Fatal("auto slots of both servers", slots, err)
	}
	objects := frozenManagedGoals(t, b, ctx.Current)
	for _, key := range []string{first, second} {
		spec, err := ResolveIngress(f.cluster, key, objects[key], objects)
		if err != nil || len(spec.Services) != 1 {
			t.Fatal("listener on its server", key, spec, err)
		}
	}
	// A listener step is named for its own server only.
	moved := objects[second]
	if _, err := ResolveIngress(f.cluster, ResourceKey("ingress", "tenant", "php-mysql", "http/"+srvA), moved, objects); err == nil {
		t.Fatal("a listener resolved under another server's key")
	}
	// One server: the step keeps its key and bytes.
	c.Sfc.Ingress.Routes[1].Node = srvA
	one, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.Sfc.Ingress.Routes[1].Node = ""
	same, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	// A line without a server is on the first line's.
	for _, plan := range []Blueprint{one, same} {
		var keys []string
		for _, s := range plan.Steps() {
			if s.Kind == "ingress" {
				keys = append(keys, s.Key)
			}
		}
		if !slices.Equal(keys, []string{first}) {
			t.Fatal("one server's listener", keys)
		}
	}
}
