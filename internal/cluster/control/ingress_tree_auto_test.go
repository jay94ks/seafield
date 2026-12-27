// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// withIngressClaim is inv with its ingress step settled on decl (a
// committed claim, as the executor leaves it).
func withIngressClaim(t *testing.T, inv deployment.Inventory, owner [32]byte, decl deployment.IngressDeclaration) deployment.Inventory {
	t.Helper()
	scope := inv.Scope()
	config, _ := json.Marshal(decl)
	key := deployment.ResourceKey("ingress", scope.Tenant, scope.App, "http")
	goal, _ := json.Marshal(deployment.GoalCommand{Schema: 1, Cluster: scope.Cluster, Tenant: scope.Tenant, App: scope.App, Deployment: scope.Deployment, Kind: "ingress", Node: "node-a", Owner: owner, Config: config})
	claim := deployment.Claim{Step: deployment.Step{Key: key, Kind: "ingress", Node: "node-a", Owner: owner, Goal: config}, Command: state.Command{Kind: state.Mutate, Actor: "node/x", Epoch: 1, RequestID: "r", Key: key, Value: string(goal)}, Result: state.Result{Code: state.Applied, Index: 5, Revision: 5, Generation: 5}, Operation: "op", Plan: [32]byte{1}}
	raw, _ := inv.Encode()
	claims, _ := json.Marshal([]deployment.Claim{claim})
	if !strings.Contains(string(raw), `"Claims":null`) {
		t.Fatal("fixture inventory already has claims")
	}
	raw = []byte(strings.Replace(string(raw), `"Claims":null`, `"Claims":`+string(claims), 1))
	out, err := deployment.DecodeInventory(raw)
	if err != nil {
		t.Fatal("inventory fixture", err)
	}
	return out
}

// acceptedIngressApp is an accepted app (or standalone) whose ingress step
// settled on decl, and the domain example.com for its tenant.
func acceptedIngressApp(t *testing.T, standalone bool, decl deployment.IngressDeclaration) (*backupCoreFixture, string) {
	t.Helper()
	f, _ := ingressGatewayAcceptedWorkloadCore(t, standalone, "tcp")
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.Deploy, access.ManageRoutes, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("domain", IngressTreeChangeAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, "example.com", tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "tenant"}})}}, state.Applied)
	scope := "held"
	if standalone {
		scope = deployment.StandaloneScopeName("tenant", "held")
	}
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	e := apps.entry(appKey("tenant", scope))
	e.Inventory = withIngressClaim(t, e.Inventory, [32]byte(f.node.Public().(ed25519.PublicKey)), decl)
	apps.setEntry(appKey("tenant", scope), e)
	f.setApps(t, apps)
	return f, scope
}

func (f *backupCoreFixture) setApps(t *testing.T, apps Apps) {
	t.Helper()
	writes, code := f.p.appsCheckpoint(f.s, apps)
	if code != state.Applied {
		t.Fatal(code)
	}
	next, _, err := state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "apps-fixture-" + itoa64(f.s.Index()), Key: AppsKey, Expected: f.s.Object(AppsKey).Revision, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil {
		t.Fatal(err)
	}
	f.s = next
}

func itoa64(n uint64) string { b, _ := json.Marshal(n); return string(b) }

func (f *backupCoreFixture) autoReport(t *testing.T, tenant, app string, appRevision uint64) state.Code {
	t.Helper()
	return f.autoReportWith(t, tenant, app, appRevision, buildinfo.Features{})
}

// autoReportWith sends the sync with the features the leader writes into it.
func (f *backupCoreFixture) autoReportWith(t *testing.T, tenant, app string, appRevision uint64, features buildinfo.Features) state.Code {
	t.Helper()
	r := IngressTreeAutoReport{Schema: 1, Cluster: f.p.Cluster, Owner: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: tenant, App: app, AppRevision: appRevision, Expected: f.s.Object(IngressTreeKey).Revision, Epoch: f.s.ModuleEpoch(), At: 10}
	r.Signature = ed25519.Sign(f.node, IngressTreeAutoReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.ResolveIngressTreeAutoReport(f.s, r.Owner, []byte(cmd.Value)); err != nil {
		t.Fatal("resolve", err)
	}
	cmd.Features = features
	cmd.RequestID = state.ReportRequestID(cmd)
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		t.Fatal(err)
	}
	f.s = next
	return res.Code
}

// An app's settled ingress lines become its Auto slots without a signed
// tree change; a repeated sync writes nothing; a manual slot in the way is
// kept and the refusal lands in AutoStatus; the app going removes its Auto
// slots and its status. A standalone (progressive app) targets itself.
func TestIngressTreeAutoFollowsTheSettledIngressStep(t *testing.T) {
	for _, standalone := range []bool{false, true} {
		decl := deployment.IngressDeclaration{Host: "shop.example.com", Routes: []deployment.IngressRouteDeclaration{{Host: "shop.example.com", Service: "web", Port: 80}, {Host: "shop.example.com", Path: "/api", Service: "web", Port: 8080, Gateway: "local", Limits: &ingress.RouteLimits{TimeoutMS: 86_400_000, IdleMS: 90_000, ResponseMS: 10_000, BodyBytes: 1024, Requests: 64}}}}
		f, scope := acceptedIngressApp(t, standalone, decl)
		by, kind := "app/held", tree.TargetApp
		if standalone {
			by, kind = "standalone/held", tree.TargetStandalone
		}
		root := tree.SlotID(tree.Address{Host: "shop.example.com", Path: "/"}, false, "")
		api := tree.SlotID(tree.Address{Host: "shop.example.com", Path: "/api"}, false, "")
		// The line's limits are read back for the slot of its address.
		limits, err := f.p.IngressRouteLimits(f.s)
		if err != nil || len(limits) != 1 || limits[ingress.AppSlot{Tenant: "tenant", App: scope, Slot: api}].TimeoutMS != 86_400_000 {
			t.Fatal("route limits", limits, err)
		}
		// So is the gateway each line is served on.
		gateways, err := f.p.IngressLineGateways(f.s)
		kinds := map[string]string{}
		for key, kind := range gateways {
			if key.Tenant != "tenant" || key.App != scope || key.Entry == "" {
				t.Fatal("line gateway", key)
			}
			kinds[key.Slot] = kind
		}
		if err != nil || len(kinds) != 2 || kinds[root] != "both" || kinds[api] != "local" {
			t.Fatal("line gateways", gateways, err)
		}

		// A manual slot sits at /api: the sync is refused and only its status is written.
		lb := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "tenant", Name: "else", Service: "web", Port: 80}}}}
		book, _ := f.p.IngressTree(f.s)
		f.apply("manual", IngressTreeChangeAction, book.Roots["tenant"], IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, "shop.example.com/api", lb)}}, state.Applied)
		plan, err := f.p.PlanIngressAuto(f.s, "tenant", scope, true)
		if err != nil || plan.InSync || len(plan.Ops) != 2 || plan.Code != string(tree.CodeManualConflict) {
			t.Fatal(standalone, plan, err)
		}
		before, _ := f.p.IngressTree(f.s)
		if code := f.autoReport(t, "tenant", scope, plan.AppRevision); code != state.Applied {
			t.Fatal(code)
		}
		book, _ = f.p.IngressTree(f.s)
		if st := book.AutoStatus["tenant/"+scope]; st.Code != string(tree.CodeManualConflict) || st.Revision != 0 || len(book.Tree.Slots) != len(before.Tree.Slots) || book.Roots["tenant"] != before.Roots["tenant"] {
			t.Fatal("refusal status", st)
		}
		if plan, _ = f.p.PlanIngressAuto(f.s, "tenant", scope, true); !plan.InSync {
			t.Fatal("same refusal planned again", plan)
		}
		// The refusal is readable with the tenant's tree.
		if view, err := f.p.ReadIngressTree(f.s, f.session, 10, "tenant"); err != nil || view.AutoStatus["tenant/"+scope].Code != string(tree.CodeManualConflict) {
			t.Fatal("tree view status", view.AutoStatus, err)
		}
		if view, _ := f.p.ReadIngressTree(f.s, f.session, 10, "other"); len(view.AutoStatus) != 0 {
			t.Fatal("another tenant reads the status", view.AutoStatus)
		}

		// The manual slot goes: the next sync writes both Auto slots.
		f.apply("manual-remove", IngressTreeChangeAction, book.Roots["tenant"], IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotRemove, "shop.example.com/api", nil)}}, state.Applied)
		plan, _ = f.p.PlanIngressAuto(f.s, "tenant", scope, true)
		// A report for another app record is refused.
		if code := f.autoReport(t, "tenant", scope, plan.AppRevision+1); code != state.ConditionFailed {
			t.Fatal("stale app revision", code)
		}
		if code := f.autoReport(t, "tenant", scope, plan.AppRevision); code != state.Applied {
			t.Fatal(code)
		}
		book, _ = f.p.IngressTree(f.s)
		s := book.Tree.Slots[root]
		if s.Auto == nil || s.Auto.By != by || s.Owner.App != scope || len(s.Entries) != 1 || s.Entries[0].Target.Kind != kind || s.Entries[0].Target.Port != 80 {
			t.Fatal("root slot", s)
		}
		if _, ok := book.Tree.Slots[api]; !ok || book.Roots["tenant"] != book.Revision || book.Last == nil || book.Last.Auto == nil || book.Last.Auto.App != scope {
			t.Fatal("api slot, root or last", book.Roots, book.Last)
		}
		if st := book.AutoStatus["tenant/"+scope]; st.Revision != book.Revision || st.Code != "" {
			t.Fatal("status", st)
		}
		// In sync: nothing to send, and a resend is refused without a write.
		if plan, _ = f.p.PlanIngressAuto(f.s, "tenant", scope, true); !plan.InSync {
			t.Fatal("not in sync", plan)
		}
		if code := f.autoReport(t, "tenant", scope, plan.AppRevision); code != state.ConditionFailed {
			t.Fatal("in-sync resend", code)
		}

		// A running app is not going: its Tasks never wait on the tree.
		if removed, revision, err := f.p.IngressAutoTeardown(f.s, "tenant", scope); err != nil || !removed || revision != 0 {
			t.Fatal("running app teardown", removed, revision, err)
		}
		// A down app (a standalone goes by its cleanup instead): its Tasks
		// wait until the sync removes its slots, then on the tree revision
		// that removed them.
		if !standalone {
			inv, _ := f.p.Apps(f.s)
			i, _ := inv.Inventory("tenant", scope)
			f.apply("down-held", "down-app", i.Revision(), AppDown{Tenant: "tenant", App: scope, Operation: "stop-held"}, state.Applied)
			if removed, _, err := f.p.IngressAutoTeardown(f.s, "tenant", scope); err != nil || removed {
				t.Fatal("down app with slots", removed, err)
			}
			plan, _ = f.p.PlanIngressAuto(f.s, "tenant", scope, true)
			if code := f.autoReport(t, "tenant", scope, plan.AppRevision); code != state.Applied {
				t.Fatal("down sync", code)
			}
			book, _ = f.p.IngressTree(f.s)
			if _, ok := book.Tree.Slots[root]; ok {
				t.Fatal("down app kept its slot")
			}
			removed, revision, err := f.p.IngressAutoTeardown(f.s, "tenant", scope)
			if err != nil || !removed || revision != book.Revision {
				t.Fatal("down app teardown", removed, revision, book.Revision, err)
			}
			if pending, err := f.p.IngressAppliedPending(f.s, revision, []string{"node-a"}); err != nil || len(pending) != 1 {
				t.Fatal("unreported node not pending", pending, err)
			}
		}

		// The app goes: its Auto slots and its status go.
		apps, _ := f.p.Apps(f.s)
		delete(apps.entryMap(), appKey("tenant", scope))
		f.setApps(t, apps)
		list, _ := f.p.IngressAutoApps(f.s)
		if len(list) != 1 || list[0] != [2]string{"tenant", scope} {
			t.Fatal("gone app with Auto slots not listed", list)
		}
		if code := f.autoReport(t, "tenant", scope, 0); code != state.Applied {
			t.Fatal(code)
		}
		book, _ = f.p.IngressTree(f.s)
		if _, ok := book.Tree.Slots[root]; ok {
			t.Fatal("gone app kept its slot")
		}
		if _, ok := book.AutoStatus["tenant/"+scope]; ok {
			t.Fatal("gone app kept its status")
		}
		if plan, _ = f.p.PlanIngressAuto(f.s, "tenant", scope, true); !plan.InSync {
			t.Fatal("gone app still to sync", plan)
		}
	}
}

// The lines' weights reach the tree: entry weights and a weighted
// rotation. Mixed weights and a weight with a balance method are refused
// into AutoStatus.
func TestIngressTreeAutoWeights(t *testing.T) {
	lines := []deployment.IngressRouteDeclaration{{Host: "shop.example.com", Service: "w2", Port: 80, Weight: 30}, {Host: "shop.example.com", Service: "w4", Port: 80, Weight: 70}}
	f, scope := acceptedIngressApp(t, false, deployment.IngressDeclaration{Host: "shop.example.com", Routes: lines})
	slot := tree.SlotID(tree.Address{Host: "shop.example.com", Path: "/"}, false, "")
	plan, err := f.p.PlanIngressAuto(f.s, "tenant", scope, true)
	if err != nil || plan.InSync {
		t.Fatal(plan, err)
	}
	if plan.Code != "" {
		t.Fatal("weights plan", plan.Code)
	}
	if code := f.autoReport(t, "tenant", scope, plan.AppRevision); code != state.Applied {
		t.Fatal(code)
	}
	book, _ := f.p.IngressTree(f.s)
	sl := book.Tree.Slots[slot]
	if sl.Rotation == nil || sl.Rotation.Method != "weighted" || sl.Entries[0].Weight+sl.Entries[1].Weight != 100 {
		t.Fatalf("weights: %+v", sl)
	}
	if plan, _ = f.p.PlanIngressAuto(f.s, "tenant", scope, true); !plan.InSync {
		t.Fatal("weighted slot planned again", plan)
	}
	for reason, bad := range map[string][]deployment.IngressRouteDeclaration{
		deployment.IngressWeightMixed:      {{Host: "shop.example.com", Service: "w2", Port: 80, Weight: 30}, {Host: "shop.example.com", Service: "w4", Port: 80}},
		deployment.IngressWeightWithMethod: {{Host: "shop.example.com", Service: "w2", Port: 80, Weight: 30, Balance: &ingress.Balance{Method: "round-robin"}}},
	} {
		_, err := ingressAutoSlotsFor(bad, true)
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatal(reason, err)
		}
		if _, err := ingressAutoSlotsFor(bad, false); err != nil {
			t.Fatal("refused without v3", reason, err)
		}
	}
}

func ingressAutoSlotsFor(lines []deployment.IngressRouteDeclaration, weights bool) ([]deployment.IngressAutoSlot, error) {
	return deployment.IngressAutoSlotsOf("tenant", "app", deployment.IngressDeclaration{Host: lines[0].Host, Routes: lines}, weights)
}
