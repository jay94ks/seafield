// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

// Two services of one listener, each on a server of its own, whose originals
// report themselves unhealthy: no order of surge waves brings the listener up,
// so the plan is refused. Without the verifying takeover the plan is made as
// before.
func TestTwoDeadServicesOfAListenerHaveNoOrder(t *testing.T) {
	x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
		web := input.Services["web"]
		web.Sfc.Nodes = []string{srvA}
		api := web
		api.Secrets, api.Sfc.Sources, api.Environment, api.DependsOn = nil, nil, nil, nil
		api.Sfc.Nodes = []string{srvB}
		attachment := api.Networks["app"]
		attachment.IPv4, attachment.IPv6 = "", ""
		api.Networks = map[string]Attachment{"app": attachment}
		input.Services["web"], input.Services["api"] = web, api
		runtime := IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}
		input.Sfc.Ingress = &IngressDeclaration{Node: srvA, Listeners: []ListenerDeclaration{{Shared: "https"}}, Runtime: runtime, Routes: []IngressRouteDeclaration{
			{ID: "web", Host: "web.test", Path: "/", Service: "web", Network: "app", Port: 8080, HealthPath: "/readyz", Node: srvA},
			{ID: "api", Host: "api.test", Path: "/", Service: "api", Network: "app", Port: 8080, HealthPath: "/readyz", Node: srvA},
		}}
	}, func(*Compose) {}, func(ctx *PlanningContext) { ctx.Features[FeatureTaskSurge] = true }, true)
	x.a.d.Active.CompletedAt = x.now
	e, ok := x.a.Execution()
	if !ok {
		t.Fatal("fixture: no execution")
	}
	for _, key := range []string{ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1"), ResourceKey("task", "tenant", "php-mysql", "api/"+srvB+"/r1")} {
		i, at := e.index(key), x.a.claim(key)
		if i < 0 || at < 0 {
			t.Fatal("fixture: ", key)
		}
		x.a.d.Active.Stages[i].Observation = &Observation{Generation: x.a.d.Claims[at].Result.Generation}
	}
	input := x.input
	for _, name := range []string{"web", "api"} {
		s := input.Services[name]
		s.Image = strings.ReplaceAll(s.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		input.Services[name] = s
	}
	ctx := x.ctx
	for key, object := range x.shared.Objects("") {
		ctx.Current[key] = object
	}
	b, err := CompileApp(input, x.f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, follows := range []bool{false, true} {
		plan, err := x.a.replacementPlanWith(b, false, true, true, splitRule{on: true, added: true, needs: true, follows: follows}, nil)
		if err != nil || plan == nil {
			t.Fatal(err)
		}
		if !follows {
			if plan.BlockedCode != "" || len(plan.Waves) != 2 {
				t.Fatalf("the plan without the verifying takeover: %+v", plan)
			}
			continue
		}
		if plan.BlockedCode != "ROLLING_DEPENDENCY_CONFLICT" || !strings.Contains(plan.Blocker, "/api/") || !strings.Contains(plan.Blocker, "/web/") {
			t.Fatalf("two dead services: %+v", plan)
		}
	}
}
