// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// toDB is the step of an ingress that reaches the db service too: the task it
// follows and its dependency come with the service.
func toDB(base Step) Step {
	step := withRoutes(base, routeTo("a.test", "/", "web"), routeTo("b.test", "/", "db"))
	step.Dependencies = append(slices.Clone(step.Dependencies), Dependency{Key: "workload/task/tenant/app/db", Condition: Healthy})
	step.Identity = []string{"workload/task/tenant/app/db", "workload/task/tenant/app/web"}
	return step
}

func inventoryOf(claims ...Claim) Inventory {
	return Inventory{d: inventoryRecord{Schema: 1, Claims: claims}}
}

func planOf(steps ...Step) Blueprint { return Blueprint{blueprintRecord{Steps: steps}} }

func markOf(a Inventory, step Step, on bool) bool {
	var claim *Claim
	if at := a.claim(step.Key); at >= 0 {
		claim = &a.d.Claims[at]
	}
	return serviceSetMark(claim, step, on, false)
}

// With app-ingress-service-set, an ingress step that reaches other services
// is a RuntimeUpdate of the same native, its dependencies and followed tasks
// included; every other case is judged as before.
func TestIngressServiceSetVerdict(t *testing.T) {
	claim, base := routeSetClaim(routeTo("a.test", "/", "web"))
	grown := toDB(base)

	if !IngressRuntimeUpdateSet(claim, grown, true, true, true, false) {
		t.Fatalf("a step with a joined service was refused: %v", IngressUpdateDiffsSet(claim, grown, true, true, true, false))
	}
	if IngressRuntimeUpdateSet(claim, grown, true, true, false, false) || IngressRuntimeUpdateSet(claim, grown, true, false, true, false) {
		t.Fatal("the verdict applied without both features")
	}
	// The same verdict with the feature off is the route-set one, text and all.
	off := strings.Join(IngressUpdateDiffs(claim, grown, true, true), "|")
	if got := strings.Join(IngressUpdateDiffsSet(claim, grown, true, true, false, false), "|"); got != off || !strings.Contains(off, "backend dependencies") {
		t.Fatalf("the refusal changed with the feature off: %q vs %q", got, off)
	}
	// A service that leaves, over a claim that carries the mark.
	grownClaim := claim
	grownClaim.Step = grown
	var g GoalCommand
	_ = json.Unmarshal([]byte(claim.Command.Value), &g)
	g.Config, g.ServiceSet, g.Follow = grown.Goal, true, grown.Identity
	grownClaim.Command.Value = string(goal(g))
	back := withRoutes(grown, routeTo("a.test", "/", "web"))
	back.Dependencies, back.Identity = base.Dependencies, base.Identity
	if !IngressRuntimeUpdateSet(grownClaim, back, true, true, true, false) {
		t.Fatalf("a step that leaves a service was refused: %v", IngressUpdateDiffsSet(grownClaim, back, true, true, true, false))
	}
	// A service the ingress keeps must stay what it was.
	other := grown
	var i IngressDeclaration
	_ = json.Unmarshal(other.Goal, &i)
	i.Routes[0].HealthPath = "/other"
	other.Goal = goal(i)
	if IngressRuntimeUpdateSet(claim, other, true, true, true, false) || !strings.Contains(strings.Join(IngressUpdateDiffsSet(claim, other, true, true, true, false), "|"), "service the ingress keeps") {
		t.Fatal("a kept service changed its backend in place")
	}
	// Another activation is not a service change.
	act := grown
	act.Activation = []Dependency{{Key: "workload/task/tenant/app/db", Condition: Healthy}}
	if IngressRuntimeUpdateSet(claim, act, true, true, true, false) {
		t.Fatal("an activation change updated in place")
	}
}

// The planner marks only what a deploy changes: turning the feature on
// changes no plan by itself.
func TestServiceSetMarkOnlyWhatTheDeployChanges(t *testing.T) {
	claim, base := routeSetClaim(routeTo("a.test", "/", "web"))
	a := inventoryOf(claim)
	if markOf(a, base, true) {
		t.Fatal("an unchanged ingress was marked when the feature came on")
	}
	if markOf(a, base, false) || markOf(a, toDB(base), false) {
		t.Fatal("a step was marked with the feature off")
	}
	if !markOf(a, toDB(base), true) {
		t.Fatal("a deploy that adds a service did not mark the ingress")
	}
	if markOf(a, withRoutes(base, routeTo("a.test", "/x", "web")), true) {
		t.Fatal("a route change that keeps the services marked the ingress")
	}
	bare := toDB(base)
	bare.Identity = nil
	if markOf(a, bare, true) {
		t.Fatal("an ingress that follows nothing was marked")
	}
	if !markOf(inventoryOf(), base, true) || markOf(inventoryOf(), base, false) {
		t.Fatal("a new ingress starts marked only with the feature on")
	}
	removed := claim
	removed.Removed = true
	if !markOf(inventoryOf(removed), base, true) {
		t.Fatal("a removed ingress coming back did not start marked")
	}
	retained := claim
	retained.Retained = true
	if markOf(inventoryOf(retained), toDB(base), true) {
		t.Fatal("a retained ingress was marked")
	}
	// Once the claim is marked the mark stays, whatever the feature says.
	marked := claim
	var g GoalCommand
	_ = json.Unmarshal([]byte(claim.Command.Value), &g)
	g.ServiceSet = true
	marked.Command.Value = string(goal(g))
	if !markOf(inventoryOf(marked), base, false) || !markOf(inventoryOf(marked), base, true) {
		t.Fatal("a marked ingress lost its mark")
	}
	// The keys an execution records, the same each time a plan is begun.
	plan := planOf(toDB(base))
	if got := a.WithIngressRouteSet(true).WithIngressServiceSet(true).serviceSetKeys(plan); !slices.Equal(got, []string{base.Key}) {
		t.Fatalf("the plan marks %v", got)
	}
	if got := a.WithIngressRouteSet(true).WithIngressServiceSet(false).serviceSetKeys(plan); len(got) != 0 {
		t.Fatalf("the plan marks %v with the feature off", got)
	}
	if got := ServiceChangeText(claim, toDB(base)); got != "serves db:8080 too" {
		t.Fatalf("the diff says %q", got)
	}
	if got := ServiceChangeText(claim, withRoutes(base)); got != "" {
		t.Fatalf("the diff says %q for an ingress that keeps its services", got)
	}
}

// A committed service-set update proves the same native whatever the
// followed tasks and dependencies became, only for a command that carries the
// mark the claim and the change call for.
func TestRetainedIngressNativeAcceptsAServiceSetUpdate(t *testing.T) {
	claim, base := routeSetClaim(routeTo("a.test", "/", "web"))
	target := toDB(base)
	var original GoalCommand
	_ = json.Unmarshal([]byte(claim.Command.Value), &original)
	next := original
	next.Config, next.Follow, next.ServiceSet = target.Goal, target.Identity, true
	command := state.Command{Key: target.Key, Value: string(goal(next)), Expected: 10}
	result := state.Result{Code: state.Applied, Index: 11, Revision: 11, Generation: 8}
	if native, ok := RetainedIngressNative(claim, target, command, result); !ok || native != claim.Native {
		t.Fatal("the original native was not retained across a service change", native, ok)
	}
	next.ServiceSet = false
	command.Value = string(goal(next))
	if _, ok := RetainedIngressNative(claim, target, command, result); ok {
		t.Fatal("a service change kept the native without the mark")
	}
	// A mark on a command that changes no service of an unmarked claim is not
	// a service-set update.
	same := withRoutes(base, routeTo("a.test", "/x", "web"))
	next = original
	next.Config, next.ServiceSet = same.Goal, true
	command.Value = string(goal(next))
	if _, ok := RetainedIngressNative(claim, same, command, result); ok {
		t.Fatal("a mark without a service change kept the native")
	}
}

func TestIngressServiceSetIsNotBaseline(t *testing.T) {
	if buildinfo.Baseline(buildinfo.AppIngressServiceSetV1) {
		t.Fatal("app-ingress-service-set is a verdict change and must not be baseline")
	}
}

func ingressVerdict(t *testing.T, a Inventory, b Blueprint) Change {
	t.Helper()
	changes, err := a.Changes(b, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Key == ResourceKey("ingress", "tenant", "php-mysql", "http") {
			return c
		}
	}
	t.Fatal("no ingress change")
	return Change{}
}

// Turning the feature on changes nothing by itself: the same file deployed
// again, or re-planned by CD, keeps the running ingress and names no diff line.
func TestServiceSetFeatureOnChangesNoPlanByItself(t *testing.T) {
	first := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
	x := redeployedFixtureBegin(t, routeSetFixture(t, first), func(*Compose) {}, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
		ctx.Features[FeatureIngressServiceSet] = true
	}, true)
	on := x.a.WithIngressRouteSet(true).WithIngressServiceSet(true)
	if c := ingressVerdict(t, on, x.b); c.Action != "Keep" {
		t.Fatalf("an unchanged ingress is %s (%s) with the feature on", c.Action, c.Reason)
	}
	if c := ingressVerdict(t, x.a, x.b); c.Action != "Keep" {
		t.Fatalf("an unchanged ingress is %s with the feature off", c.Action)
	}
	if e, ok := x.a.Execution(); ok && len(e.d.ServiceSets) != 0 && !slices.Contains(e.d.ServiceSets, ResourceKey("ingress", "tenant", "php-mysql", "http")) {
		t.Fatalf("an execution marks %v", e.d.ServiceSets)
	}
	// Beginning the same plan again is the same operation: idempotent.
	for _, in := range []Inventory{on, x.a} {
		again, err := in.Begin(in.Revision(), x.f.c, PlanningContext{Features: map[string]bool{FeatureIngressRouteSet: true, FeatureIngressServiceSet: true}}, x.b, "second", "submitter", 1, false)
		if err == nil && again.Revision() == in.Revision() {
			t.Fatal("a second operation began as the first")
		}
	}
}

// A route to a service the ingress did not reach is a RuntimeUpdate of the
// same native with the feature on (and its diff says what joins); without it
// the deploy is refused as before, with the route-set text.
func TestServiceJoinsWithAndWithoutTheFeature(t *testing.T) {
	first := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
	admin := IngressRouteDeclaration{Host: "app.test", Path: "/admin", Service: "db", Port: 3306, HealthPath: "/readyz"}
	add := func(input *Compose) {
		input.Sfc.Ingress.Routes = append(slices.Clone(input.Sfc.Ingress.Routes), admin)
	}
	features := func(serviceSet bool) func(*PlanningContext) {
		return func(ctx *PlanningContext) {
			ctx.Features["test-allow-refusal"] = true
			ctx.Features[FeatureIngressRouteSet] = true
			ctx.Features[FeatureIngressServiceSet] = serviceSet
		}
	}
	off := redeployedFixtureBegin(t, routeSetFixture(t, first), add, features(false), true)
	if off.beginErr == nil || !strings.Contains(off.beginErr.Error(), "TRANSITION_REQUIRED") && !strings.Contains(off.beginErr.Error(), "route backends") {
		t.Fatalf("without the feature the deploy gave %v", off.beginErr)
	}
	on := redeployedFixtureBegin(t, routeSetFixture(t, first), add, features(true), true)
	if on.beginErr != nil {
		t.Fatalf("with the feature the deploy was refused: %v", on.beginErr)
	}
	c := ingressVerdict(t, on.a.WithIngressRouteSet(true).WithIngressServiceSet(true), on.b)
	if c.Action != "RuntimeUpdate" {
		t.Fatalf("a joined service is %s (%s)", c.Action, c.Reason)
	}
	key := ResourceKey("ingress", "tenant", "php-mysql", "http")
	if e, ok := on.a.Execution(); !ok || !slices.Contains(e.d.ServiceSets, key) {
		t.Fatal("the execution of a deploy that adds a service does not mark the ingress")
	}
}

// The committed mark reaches the spec the node builds: the goal's ServiceSet
// becomes the spec's, and only on an ingress that follows tasks.
func TestResolveIngressCarriesTheServiceSetMark(t *testing.T) {
	f, c, ctx := replicaFixture(t)
	i := &IngressDeclaration{Node: srvA, Host: "app.test", Listeners: []ListenerDeclaration{{Address: "192.0.2.11:8080"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}}
	i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "web", 8080, "/readyz"
	c.Sfc.Ingress = i
	b, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	objects := frozenManagedGoals(t, b, ctx.Current)
	key := ResourceKey("ingress", "tenant", "php-mysql", "http")
	plain, err := ResolveIngress(f.cluster, key, objects[key], objects)
	if err != nil || plain.ServiceSet || plain.Continues != "" {
		t.Fatalf("an unmarked goal gave a marked spec: %v", err)
	}
	var g GoalCommand
	if err := json.Unmarshal([]byte(objects[key].Value), &g); err != nil {
		t.Fatal(err)
	}
	g.ServiceSet = true
	marked := objects[key]
	marked.Value = string(goal(g))
	objects[key] = marked
	spec, err := ResolveIngress(f.cluster, key, marked, objects)
	if err != nil || !spec.ServiceSet || spec.Continues != "" {
		t.Fatalf("a marked goal did not give a marked spec: %v", err)
	}
}

// A grow cancelled or replaced halfway plans from the claim as applied: an
// ingress whose claim already carries the joined service and the mark is kept
// when the next deploy names the same list, and a deploy back to the shorter
// list is a shrink of the same native.
func TestInterruptedGrowPlansFromTheAppliedClaim(t *testing.T) {
	claim, base := routeSetClaim(routeTo("a.test", "/", "web"))
	grown := toDB(base)
	applied := claim
	applied.Step = grown
	var g GoalCommand
	_ = json.Unmarshal([]byte(claim.Command.Value), &g)
	g.Config, g.ServiceSet, g.Follow = grown.Goal, true, grown.Identity
	applied.Command.Value = string(goal(g))
	if !sameConfig(applied, grown) {
		t.Fatal("the same list over the applied claim is not kept")
	}
	if !markOf(inventoryOf(applied), grown, false) {
		t.Fatal("the applied claim lost its mark")
	}
	back := withRoutes(grown, routeTo("a.test", "/", "web"))
	back.Dependencies, back.Identity = base.Dependencies, base.Identity
	if sameConfig(applied, back) || !IngressRuntimeUpdateSet(applied, back, true, true, true, false) {
		t.Fatal("going back to the shorter list is not a shrink of the same native")
	}
	// With the grow not applied the claim is the old one: the same deploy
	// plans the grow again, marked.
	if !markOf(inventoryOf(claim), grown, true) {
		t.Fatal("a grow over the unchanged claim was not marked")
	}
}

func onNetwork(r IngressRouteDeclaration, network string) IngressRouteDeclaration {
	r.Network = network
	return r
}

func withDeps(step Step, identity []string, deps ...Dependency) Step {
	step.Identity = identity
	step.Dependencies = deps
	return step
}

// A marked ingress may differ in its dependencies and followed tasks only by
// what joining or leaving services bring or take: a service that stays keeps
// its tasks and the networks it reaches.
func TestServiceSetDependenciesBelongToTheServicesThatMove(t *testing.T) {
	web := "workload/task/tenant/app/web"
	db := "workload/task/tenant/app/db"
	cache := "workload/task/tenant/app/cache"
	appNet := Dependency{Key: "workload/bridge/tenant/app/app/" + srvA, Condition: Applied}
	dbNet := Dependency{Key: "workload/bridge/tenant/app/dbnet/" + srvA, Condition: Applied}
	otherNet := Dependency{Key: "workload/bridge/tenant/app/other/" + srvA, Condition: Applied}
	taskDep := func(k string) Dependency { return Dependency{Key: k, Condition: Healthy} }

	claim, base := routeSetClaim(onNetwork(routeTo("a.test", "/", "web"), "app"))
	base = withDeps(base, []string{web}, taskDep(web), appNet)
	claim.Step = base
	var g GoalCommand
	_ = json.Unmarshal([]byte(claim.Command.Value), &g)
	g.ServiceSet, g.Follow = true, base.Identity
	claim.Command.Value = string(goal(g))
	refused := func(name string, step Step, want string) {
		t.Helper()
		if IngressRuntimeUpdateSet(claim, step, true, true, true, false) {
			t.Errorf("%s: updated in place", name)
			return
		}
		if got := strings.Join(IngressUpdateDiffsSet(claim, step, true, true, true, false), "|"); !strings.Contains(got, want) {
			t.Errorf("%s: the refusal %q does not name %q", name, got, want)
		}
	}
	// Same services, another network pin or another followed task.
	same := withRoutes(base, onNetwork(routeTo("a.test", "/", "web"), "app"))
	refused("another network pin", withDeps(same, []string{web}, taskDep(web), appNet, otherNet), "backend dependencies of a service the ingress keeps")
	refused("another followed task", withDeps(same, []string{web, cache}, taskDep(web), taskDep(cache), appNet), "followed backend tasks of a service the ingress keeps")
	refused("a pin dropped", withDeps(same, []string{web}, taskDep(web)), "backend dependencies of a service the ingress keeps")
	// The same change next to a joining service.
	join := withRoutes(base, onNetwork(routeTo("a.test", "/", "web"), "app"), onNetwork(routeTo("b.test", "/", "db"), "dbnet"))
	ok := withDeps(join, []string{db, web}, taskDep(db), taskDep(web), appNet, dbNet)
	if !IngressRuntimeUpdateSet(claim, ok, true, true, true, false) {
		t.Fatalf("a joining service with its task and network was refused: %v", IngressUpdateDiffsSet(claim, ok, true, true, true, false))
	}
	refused("an unrelated network next to a join", withDeps(join, []string{db, web}, taskDep(db), taskDep(web), appNet, dbNet, otherNet), "backend dependencies of a service the ingress keeps")
	refused("an unrelated task next to a join", withDeps(join, []string{cache, db, web}, taskDep(db), taskDep(cache), taskDep(web), appNet, dbNet), "followed backend tasks of a service the ingress keeps")
	// Two services share a network, one leaves: the pin stays, and a step that
	// drops it is refused.
	both := claim
	bothStep := withDeps(withRoutes(base, onNetwork(routeTo("a.test", "/", "web"), "app"), onNetwork(routeTo("b.test", "/", "db"), "app")), []string{db, web}, taskDep(db), taskDep(web), appNet)
	both.Step = bothStep
	var h GoalCommand
	_ = json.Unmarshal([]byte(claim.Command.Value), &h)
	h.Config, h.Follow = bothStep.Goal, bothStep.Identity
	both.Command.Value = string(goal(h))
	leave := withDeps(withRoutes(bothStep, onNetwork(routeTo("a.test", "/", "web"), "app")), []string{web}, taskDep(web), appNet)
	if !IngressRuntimeUpdateSet(both, leave, true, true, true, false) {
		t.Fatalf("a leaving service that shares the network was refused: %v", IngressUpdateDiffsSet(both, leave, true, true, true, false))
	}
	dropped := withDeps(leave, []string{web}, taskDep(web))
	if IngressRuntimeUpdateSet(both, dropped, true, true, true, false) {
		t.Fatal("a shared network pin was dropped with the leaving service")
	}
	// A network only the leaving service reached goes with it.
	lonely := both
	lonelyStep := withDeps(withRoutes(bothStep, onNetwork(routeTo("a.test", "/", "web"), "app"), onNetwork(routeTo("b.test", "/", "db"), "dbnet")), []string{db, web}, taskDep(db), taskDep(web), appNet, dbNet)
	lonely.Step = lonelyStep
	h.Config, h.Follow = lonelyStep.Goal, lonelyStep.Identity
	lonely.Command.Value = string(goal(h))
	gone := withDeps(withRoutes(lonelyStep, onNetwork(routeTo("a.test", "/", "web"), "app")), []string{web}, taskDep(web), appNet)
	if !IngressRuntimeUpdateSet(lonely, gone, true, true, true, false) {
		t.Fatalf("a network only the leaving service reached was kept: %v", IngressUpdateDiffsSet(lonely, gone, true, true, true, false))
	}
}

// A service leaves with its last route: the deploy changes only the ingress
// (the service's Task is still claimed and running), and the Task cannot be
// retired while that deploy is unfinished, so its retirement starts only after
// the listener has reported the move done (a listener that has not drained
// the leaving service is not Ready for its deploy).
func TestServiceLeavesBeforeItsTaskCanBeRetired(t *testing.T) {
	first := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
	admin := IngressRouteDeclaration{Host: "app.test", Path: "/admin", Service: "db", Port: 3306, HealthPath: "/readyz"}
	both := func(f *fixture, in *Compose, ctx *PlanningContext) {
		routeSetFixture(t, first)(f, in, ctx)
		in.Sfc.Ingress.Routes = append(slices.Clone(in.Sfc.Ingress.Routes), admin)
	}
	shrink := func(in *Compose) { in.Sfc.Ingress.Routes = []IngressRouteDeclaration{first} }
	x := redeployedFixtureBegin(t, both, shrink, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
		ctx.Features[FeatureIngressServiceSet] = true
	}, true)
	key := ResourceKey("ingress", "tenant", "php-mysql", "http")
	e, ok := x.a.Execution()
	if !ok || !slices.Contains(e.d.ServiceSets, key) {
		t.Fatal("a deploy that drops a service's last route does not mark the ingress")
	}
	if c := ingressVerdict(t, x.a.WithIngressRouteSet(true).WithIngressServiceSet(true), x.b); c.Action != "RuntimeUpdate" {
		t.Fatalf("a leaving service is %s (%s)", c.Action, c.Reason)
	}
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	if x.a.claim(db) < 0 || x.a.d.Claims[x.a.claim(db)].Removed {
		t.Fatal("the leaving service's Task was touched by the deploy")
	}
	_, err := x.a.Retire(x.a.Revision(), x.f.c, "alice", "retire-db", "submitter", 1, []string{db}, false)
	if err == nil || !strings.Contains(err.Error(), "ORIGINAL_OPERATION_PENDING") {
		t.Fatalf("%v: the leaving service's Task was retired while the deploy that moves its route is unfinished", err)
	}
}

// With app-ingress-replica-set, another set of Tasks behind a service the
// ingress keeps is a RuntimeUpdate of the same native. Without it, the step is
// judged as before.
func TestIngressReplicaSetVerdict(t *testing.T) {
	claim, base := routeSetClaim(routeTo("a.test", "/", "web"))
	more := base
	more.Identity = append(slices.Clone(base.Identity), "workload/task/tenant/app/web/node-b")
	more.Dependencies = append(slices.Clone(base.Dependencies), Dependency{Key: "workload/task/tenant/app/web/node-b", Condition: Healthy})

	if IngressRuntimeUpdateSet(claim, more, true, true, true, false) {
		t.Fatal("another replica set updated in place without the feature")
	}
	if !IngressRuntimeUpdateSet(claim, more, true, true, true, true) {
		t.Fatalf("another replica was refused: %v", IngressUpdateDiffsSet(claim, more, true, true, true, true))
	}
	if IngressRuntimeUpdateSet(claim, more, true, true, false, true) || IngressRuntimeUpdateSet(claim, more, true, false, true, true) {
		t.Fatal("the verdict applied without the service-set features")
	}
	if serviceSetMark(&claim, more, true, false) || !serviceSetMark(&claim, more, true, true) {
		t.Fatal("only the replica-set verdict marks a step for its replicas")
	}
}
