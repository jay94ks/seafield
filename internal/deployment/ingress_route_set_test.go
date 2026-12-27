// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func routeSetClaim(routes ...IngressRouteDeclaration) (Claim, Step) {
	i := IngressDeclaration{Node: srvA, Host: "a.test", Listeners: []ListenerDeclaration{{Shared: "https"}}, Routes: routes}
	i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "web", 8080, "/"
	deps := []Dependency{{Key: "workload/task/tenant/app/web", Condition: Healthy}}
	step := Step{Key: "ingress/app/tenant/app/http", Kind: "ingress", Node: srvA, Owner: [32]byte{1}, Goal: goal(i), Dependencies: deps, Identity: []string{"workload/task/tenant/app/web"}}
	original := GoalCommand{Schema: 1, Kind: "ingress", Node: srvA, Owner: step.Owner, Config: step.Goal, Follow: step.Identity}
	return Claim{Step: step, Command: state.Command{Key: step.Key, Value: string(goal(original))}, Result: state.Result{Code: state.Applied, Index: 10, Revision: 10, Generation: 8}, Native: "ingress/original"}, step
}

func routeTo(host, path, service string) IngressRouteDeclaration {
	return IngressRouteDeclaration{Host: host, Path: path, Service: service, Port: 8080, HealthPath: "/"}
}

func withRoutes(step Step, routes ...IngressRouteDeclaration) Step {
	var i IngressDeclaration
	if err := json.Unmarshal(step.Goal, &i); err != nil {
		panic(err)
	}
	i.Routes = routes
	step.Goal = goal(i)
	return step
}

// With app-ingress-route-set, routes added, removed or reordered while the
// ingress reaches the same backends are a RuntimeUpdate of the same native;
// without it only a same-count change is, as before.
func TestIngressRouteSetVerdict(t *testing.T) {
	a, b, c := routeTo("a.test", "/", "web"), routeTo("b.test", "/", "web"), routeTo("a.test", "/x", "web")
	claim, base := routeSetClaim(a, b)
	cases := []struct {
		name         string
		routes       []IngressRouteDeclaration
		off, on      bool
		differsOnOff string
	}{
		{"same", []IngressRouteDeclaration{a, b}, true, true, ""},
		{"reordered", []IngressRouteDeclaration{b, a}, true, true, ""},
		{"added", []IngressRouteDeclaration{a, b, c}, false, true, "number of routes"},
		{"removed", []IngressRouteDeclaration{a}, false, true, "number of routes"},
		{"moved to another path", []IngressRouteDeclaration{a, c}, true, true, ""},
		{"another port of the same service", []IngressRouteDeclaration{a, {Host: "b.test", Path: "/", Service: "web", Port: 9090, HealthPath: "/"}}, false, false, "route backends"},
		{"another service", []IngressRouteDeclaration{a, routeTo("b.test", "/", "db")}, false, false, "route backends"},
	}
	for _, tc := range cases {
		step := withRoutes(base, tc.routes...)
		if got := IngressRuntimeUpdateWith(claim, step, false, false); got != tc.off {
			t.Errorf("%s: without the feature = %v, want %v", tc.name, got, tc.off)
		}
		if got := IngressRuntimeUpdateWith(claim, step, false, true); got != tc.on {
			t.Errorf("%s: with the feature = %v, want %v", tc.name, got, tc.on)
		}
		diffs := strings.Join(IngressUpdateDiffs(claim, step, false, tc.on), ",")
		if tc.on && diffs != "" {
			t.Errorf("%s: names %q although it updates in place", tc.name, diffs)
		}
		if !tc.on && !strings.Contains(diffs, "route backends") && tc.differsOnOff != "number of routes" && diffs == "" {
			t.Errorf("%s: a refusal names nothing", tc.name)
		}
	}
	// A service the ingress did not follow before changes its dependencies and
	// the followed tasks: not an in-place change, and the refusal says which.
	step := withRoutes(base, a, b, routeTo("c.test", "/", "db"))
	step.Dependencies = append(slices.Clone(step.Dependencies), Dependency{Key: "workload/task/tenant/app/db", Condition: Healthy})
	step.Identity = []string{"workload/task/tenant/app/db", "workload/task/tenant/app/web"}
	if IngressRuntimeUpdateWith(claim, step, true, true) {
		t.Fatal("a route to a service the ingress did not follow updated in place")
	}
	diffs := strings.Join(IngressUpdateDiffs(claim, step, true, true), "|")
	for _, want := range []string{"backend dependencies", "followed backend tasks", "route backends"} {
		if !strings.Contains(diffs, want) {
			t.Errorf("refusal %q does not name %q", diffs, want)
		}
	}
}

// What a committed route-set update proves: the same native, with the
// followed tasks and dependencies unchanged.
func TestRetainedIngressNativeAcceptsARouteSetUpdate(t *testing.T) {
	a, b, c := routeTo("a.test", "/", "web"), routeTo("b.test", "/", "web"), routeTo("a.test", "/x", "web")
	claim, base := routeSetClaim(a, b)
	target := withRoutes(base, a, b, c)
	var original GoalCommand
	if err := json.Unmarshal([]byte(claim.Command.Value), &original); err != nil {
		t.Fatal(err)
	}
	next := original
	next.Config = target.Goal
	command := state.Command{Key: target.Key, Value: string(goal(next)), Expected: 10}
	result := state.Result{Code: state.Applied, Index: 11, Revision: 11, Generation: 8}
	if native, ok := RetainedIngressNative(claim, target, command, result); !ok || native != claim.Native {
		t.Fatal("the original native was not retained across a route change", native, ok)
	}
	next.Follow = []string{"workload/task/tenant/app/other"}
	command.Value = string(goal(next))
	if _, ok := RetainedIngressNative(claim, target, command, result); ok {
		t.Fatal("a changed followed set kept the native")
	}
}

func TestIngressRouteSetIsNotBaseline(t *testing.T) {
	if buildinfo.Baseline(buildinfo.AppIngressRouteSetV1) {
		t.Fatal("app-ingress-route-set is a verdict change and must not be baseline")
	}
}

func routeSetFixture(t *testing.T, routes ...IngressRouteDeclaration) func(*fixture, *Compose, *PlanningContext) {
	return func(_ *fixture, input *Compose, _ *PlanningContext) {
		i := &IngressDeclaration{Node: srvB, Host: "app.test", Gateway: "external", Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}}
		i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "web", 8080, "/readyz"
		if len(routes) > 0 {
			// Routes replace the single backend and host of the line.
			i.Host = ""
			i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "", 0, ""
			i.Routes = routes
		}
		input.Sfc.Ingress = i
	}
}

// A deploy that only adds routes to services the ingress already reaches, all
// Tasks kept: with the feature the diff says RuntimeUpdate and the deploy
// begins; without it the diff says Replace and the deploy is refused with
// TRANSITION_REQUIRED, --replace-all included (no Task changes, so there is
// nothing to replace at once).
func TestAddedRoutesDiffAndBeginAgree(t *testing.T) {
	first := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
	second := IngressRouteDeclaration{Host: "app.test", Path: "/api", Service: "web", Port: 8080, HealthPath: "/readyz"}
	third := IngressRouteDeclaration{Host: "other.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
	add := func(input *Compose) {
		input.Sfc.Ingress.Routes = append(slices.Clone(input.Sfc.Ingress.Routes), second, third)
	}
	x := redeployedFixtureBegin(t, routeSetFixture(t, first), add, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
	}, true)
	key := ResourceKey("ingress", "tenant", "php-mysql", "http")
	verdict := func(a Inventory) string {
		changes, err := a.Changes(x.b, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			if c.Key == key {
				return c.Action
			}
		}
		t.Fatal("no ingress change")
		return ""
	}
	if got := verdict(x.a.WithIngressRouteSet(true)); got != "RuntimeUpdate" {
		t.Fatal("with the feature the diff says", got)
	}
	if got := verdict(x.a.WithIngressRouteSet(false)); got != "Replace" {
		t.Fatal("without the feature the diff says", got)
	}
}

func TestRemovedRoutesDiffAndBeginAgree(t *testing.T) {
	first := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
	second := IngressRouteDeclaration{Host: "app.test", Path: "/api", Service: "web", Port: 8080, HealthPath: "/readyz"}
	x := redeployedFixtureBegin(t, routeSetFixture(t, first, second), func(input *Compose) { input.Sfc.Ingress.Routes = input.Sfc.Ingress.Routes[:1] }, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
	}, true)
	changes, err := x.a.WithIngressRouteSet(true).Changes(x.b, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Key == ResourceKey("ingress", "tenant", "php-mysql", "http") && c.Action != "RuntimeUpdate" {
			t.Fatal("a removed route gave", c.Action)
		}
	}
}

// Without the feature adding a route is refused with TRANSITION_REQUIRED,
// --replace-all too; with it the same deploy begins, replace-all or not.
func TestAddedRoutesBeginWithAndWithoutTheFeature(t *testing.T) {
	first := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
	second := IngressRouteDeclaration{Host: "app.test", Path: "/api", Service: "web", Port: 8080, HealthPath: "/readyz"}
	add := func(input *Compose) {
		input.Sfc.Ingress.Routes = append(slices.Clone(input.Sfc.Ingress.Routes), second)
	}
	for _, replaceAll := range []bool{false, true} {
		off := redeployedFixtureBegin(t, routeSetFixture(t, first), add, func(ctx *PlanningContext) {
			ctx.Features["test-allow-refusal"] = true
			ctx.Features[FeatureReplaceAll] = replaceAll
		}, true)
		var refusal *InputError
		if !errors.As(off.beginErr, &refusal) || refusal.Code != "TRANSITION_REQUIRED" {
			t.Fatalf("replace-all=%v: without the feature the deploy gave %v", replaceAll, off.beginErr)
		}
		on := redeployedFixtureBegin(t, routeSetFixture(t, first), add, func(ctx *PlanningContext) {
			ctx.Features["test-allow-refusal"] = true
			ctx.Features[FeatureReplaceAll] = replaceAll
			ctx.Features[FeatureIngressRouteSet] = true
		}, true)
		if on.beginErr != nil {
			t.Fatalf("replace-all=%v: with the feature the deploy was refused: %v", replaceAll, on.beginErr)
		}
	}
}

// A single backend line and a list of routes name their backend pools
// differently, so turning one into the other is not an in-place change.
func TestRouteSetKeepsTheSingleBackendFormReplaced(t *testing.T) {
	claim, base := routeSetClaim()
	step := withRoutes(base, routeTo("a.test", "/", "web"))
	if IngressRuntimeUpdateWith(claim, step, false, true) {
		t.Fatal("a single backend became a list of routes in place")
	}
	if !strings.Contains(strings.Join(IngressUpdateDiffs(claim, step, false, true), "|"), "routes against a single backend") {
		t.Fatal("the refusal does not name the form change")
	}
}

// An ingress that really needs a new generation with no Task changing says
// what differs in its refusal (with the feature on).
func TestIngressRefusalNamesWhatDiffers(t *testing.T) {
	first := IngressRouteDeclaration{Host: "app.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz"}
	other := IngressRouteDeclaration{Host: "app.test", Path: "/api", Service: "web", Port: 9090, HealthPath: "/readyz"}
	x := redeployedFixtureBegin(t, routeSetFixture(t, first), func(input *Compose) {
		input.Sfc.Ingress.Routes = append(slices.Clone(input.Sfc.Ingress.Routes), other)
	}, func(ctx *PlanningContext) {
		ctx.Features["test-allow-refusal"] = true
		ctx.Features[FeatureIngressRouteSet] = true
	}, true)
	var refusal *InputError
	if !errors.As(x.beginErr, &refusal) || refusal.Code != "TRANSITION_REQUIRED" || !strings.Contains(refusal.Path, "route backends") {
		t.Fatalf("the refusal does not name what differs: %v", x.beginErr)
	}
}
