// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// The app diff preview lists only the Auto slots a deploy would add, change
// or remove, and marks a hand-made slot in the way.
func TestAppDiffIngressSlotChanges(t *testing.T) {
	decl := deployment.IngressDeclaration{Host: "shop.example.com", Routes: []deployment.IngressRouteDeclaration{{Host: "shop.example.com", Service: "web", Port: 80}, {Host: "shop.example.com", Path: "/api", Service: "web", Port: 8080}}}
	f, scope := acceptedIngressApp(t, false, decl)
	apps, _ := f.p.Apps(f.s)
	want, err := apps.entries[appKey("tenant", scope)].Inventory.IngressAutoSlots("", false)
	if err != nil || len(want) != 2 {
		t.Fatal(want, err)
	}
	lb := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "tenant", Name: "else", Service: "web", Port: 80}}}}
	book, _ := f.p.IngressTree(f.s)
	f.apply("manual", IngressTreeChangeAction, book.Roots["tenant"], IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, "shop.example.com/api", lb)}}, state.Applied)
	got, err := f.p.ingressSlotChanges(f.s, "tenant", scope, want)
	if err != nil || len(got) != 2 || got[0].Change != "add" || got[0].Address.Path != "/" || got[0].Manual ||
		got[1].Change != "change" || got[1].Address.Path != "/api" || !got[1].Manual || len(got[1].Before) != 1 || got[1].Before[0].Target.Name != "else" {
		t.Fatal("before sync", got, err)
	}

	book, _ = f.p.IngressTree(f.s)
	f.apply("manual-remove", IngressTreeChangeAction, book.Roots["tenant"], IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotRemove, "shop.example.com/api", nil)}}, state.Applied)
	plan, _ := f.p.PlanIngressAuto(f.s, "tenant", scope, true)
	if code := f.autoReport(t, "tenant", scope, plan.AppRevision); code != state.Applied {
		t.Fatal(code)
	}
	if got, _ = f.p.ingressSlotChanges(f.s, "tenant", scope, want); len(got) != 0 {
		t.Fatal("in sync", got)
	}
	moved := []deployment.IngressAutoSlot{want[0], {Address: tree.Address{Host: "shop.example.com", Path: "/v2"}, Entries: want[1].Entries}}
	moved[0].Entries = []tree.Entry{{ID: "e-other", Target: tree.Target{Kind: tree.TargetApp, Tenant: "tenant", Name: scope, Service: "web", Port: 81}}}
	got, _ = f.p.ingressSlotChanges(f.s, "tenant", scope, moved)
	if len(got) != 3 || got[0].Change != "change" || got[0].Address.Path != "/" || len(got[0].Before) != 1 || got[0].Entries[0].Target.Port != 81 ||
		got[1].Change != "remove" || got[1].Address.Path != "/api" || len(got[1].Entries) != 0 || len(got[1].Before) != 1 ||
		got[2].Change != "add" || got[2].Address.Path != "/v2" {
		t.Fatal("changes", got)
	}
}

// A plan with x-sfc.ingress weights is refused with NoIngressWeights (never
// set by sfcd 0.1.0); without weights, or without the option, it plans.
func TestAppPlanIngressWeightsWaitForV3(t *testing.T) {
	line := func(service string, weight uint32) deployment.IngressRouteDeclaration {
		return deployment.IngressRouteDeclaration{Host: "app.example.com", Service: service, Port: 8080, Weight: weight}
	}
	weighted, err := deployment.IngressAutoSlotsOf("tenant", "app", deployment.IngressDeclaration{Host: "app.example.com", Routes: []deployment.IngressRouteDeclaration{line("w2", 30), line("w4", 70)}}, true)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := deployment.IngressAutoSlotsOf("tenant", "app", deployment.IngressDeclaration{Host: "app.example.com", Routes: []deployment.IngressRouteDeclaration{line("w2", 0), line("w4", 0)}}, true)
	err = ingressWeightsAllowed(weighted, AppPlanOptions{NoIngressWeights: true})
	if input, ok := err.(*deployment.InputError); !ok || input.Code != "INVALID_INGRESS_ROUTE" || input.Path != "x-sfc.ingress "+deployment.IngressWeightNeedsV3 {
		t.Fatal(err)
	}
	if ingressWeightsAllowed(weighted, AppPlanOptions{}) != nil || ingressWeightsAllowed(plain, AppPlanOptions{NoIngressWeights: true}) != nil {
		t.Fatal("refused")
	}
}

// An app.yaml path at or under /.seafield is refused before submission
// (INGRESS_MAPPABLE_RESERVED); reading the yaml still accepts it, so an
// older app replays.
func TestAppPlanRefusesSeafieldPath(t *testing.T) {
	slots := func(path string) []deployment.IngressAutoSlot {
		t.Helper()
		out, err := deployment.IngressAutoSlotsOf("tenant", "app", deployment.IngressDeclaration{Host: "app.example.com", Routes: []deployment.IngressRouteDeclaration{{Host: "app.example.com", Path: path, Service: "web", Port: 8080}}}, true)
		if err != nil {
			t.Fatal(path, err)
		}
		return out
	}
	for _, p := range []string{"/.seafield", "/.seafield/img"} {
		if input, ok := deployment.IngressSeafieldRefusal(slots(p)).(*deployment.InputError); !ok || input.Code != "INGRESS_MAPPABLE_RESERVED" {
			t.Fatal("app path under /.seafield accepted", p)
		}
	}
	for _, p := range []string{"/", "/.seafieldx", "/x/.seafield"} {
		if err := deployment.IngressSeafieldRefusal(slots(p)); err != nil {
			t.Fatal(p, err)
		}
	}
}
