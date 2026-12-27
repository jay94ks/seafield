// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// gatewayProgress applies one signed progress report of the step's owner.
func gatewayProgress(t *testing.T, f *backupCoreFixture, keys map[[32]byte]ed25519.PrivateKey, step deployment.Step, action string, observation *deployment.Observation, consumers ...bool) state.Result {
	t.Helper()
	apps, _ := f.p.Apps(f.s)
	i, _ := apps.Inventory("tenant", gatewayApp)
	execution, _ := apps.Execution("tenant", gatewayApp)
	key := keys[step.Owner]
	r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(key.Public().(ed25519.PublicKey)), Tenant: "tenant", App: gatewayApp, Operation: execution.ActiveOperation(), Key: step.Key, Action: action, Observation: observation, Expected: i.Revision(), At: 1 << 40, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("gw-%d-%s", f.s.Index(), action), GatewayConsumers: len(consumers) > 0 && consumers[0]}
	if StageReport(r.Action) {
		r.Stage = f.p.StageDigest(f.s, r.Tenant, r.App, r.Key)
	}
	r.Signature = ed25519.Sign(key, AppProgressBytes(r))
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	var result state.Result
	f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// The hsim shape executed: node-b is a gateway the tenant does not list, on
// the node default limit; every step of the plan is prepared, sent, applied
// (the step's original command) and collected from its owner's key, the
// task and network reference observed healthy first.
func TestExecutionOfUnlistedGatewayNodeEndToEnd(t *testing.T) {
	if refused := gatewayExecution(t, true); refused != "" {
		t.Fatalf("with app-gateway-backend-grant the gateway step must commit: %s", refused)
	}
}

// Without the feature the plan has no mark and the verdict is the old one:
// the gateway has no network reference, so its ingress goal is refused.
func TestExecutionOfUnlistedGatewayNodeWithoutGrantKeepsTheRefusal(t *testing.T) {
	if refused := gatewayExecution(t, false); !strings.Contains(refused, "ingress/app/tenant/gw/http") {
		t.Fatalf("the old verdict changed: %q", refused)
	}
}

// gatewayExecution drives the plan and returns "" when every step committed,
// else the key of the step whose original command was refused.
func gatewayExecution(t *testing.T, grant bool) string {
	_, _, refused := gatewayRun(t, grant, false)
	return refused
}

func gatewayRun(t *testing.T, grant, stamp bool) (*backupCoreFixture, map[[32]byte]ed25519.PrivateKey, string) {
	f, b := gatewayDiffFixtureOnly(t, true)
	features, opts := gatewayDeployFeaturesWith(t, true, grant)
	q := gatewayUpload(t, f, opts)
	op, command := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
	_ = op
	command.Features = features
	applyDownCAS(t, f, command, state.Applied)
	keys := map[[32]byte]ed25519.PrivateKey{[32]byte(f.node.Public().(ed25519.PublicKey)): f.node, [32]byte(b.Public().(ed25519.PublicKey)): b}
	return f, keys, gatewaySteps(t, f, keys, stamp)
}

// gatewayApp is the app gatewayProgress and gatewaySteps drive.
var gatewayApp = "gw"

// gatewaySteps runs every step of the begun app and returns the key of the
// step whose command was refused.
func gatewaySteps(t *testing.T, f *backupCoreFixture, keys map[[32]byte]ed25519.PrivateKey, stamp bool) string {
	t.Helper()
	apps, _ := f.p.Apps(f.s)
	execution, _ := apps.Execution("tenant", gatewayApp)
	for _, step := range execution.Steps() {
		t.Log("step", step.Kind, step.Key, "on", step.Node)
	}
	for _, step := range execution.Steps() {
		for _, action := range []string{"prepare", "send"} {
			if r := gatewayProgress(t, f, keys, step, action, nil, stamp); r.Code != state.Applied {
				t.Fatalf("%s %s %s: %+v", action, step.Kind, step.Key, r)
			}
		}
		apps, _ = f.p.Apps(f.s)
		execution, _ = apps.Execution("tenant", gatewayApp)
		stage, _ := execution.Stage(step.Key)
		if stage.Command != nil && !stage.Noop {
			var result state.Result
			var err error
			traced := func(b, a state.State, c state.Command) error {
				st, e := f.p.ValidateManagedStage(b, a, c)
				if e != nil {
					t.Logf("validate of %s: stage=%q err=%v", c.Key, st, e)
				}
				return e
			}
			f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, *stage.Command, traced, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
			if err != nil {
				t.Fatal(err)
			}
			if result.Code != state.Applied {
				return step.Key
			}
		}
		if r := gatewayProgress(t, f, keys, step, "collect", nil, stamp); r.Code != state.Applied {
			t.Fatalf("collect %s %s: %+v", step.Kind, step.Key, r)
		}
		if step.Kind == "ingress" {
			continue
		}
		// The owner's applied, healthy fact: later steps wait for it.
		apps, _ = f.p.Apps(f.s)
		execution, _ = apps.Execution("tenant", gatewayApp)
		stage, _ = execution.Stage(step.Key)
		o := deployment.Observation{Cluster: f.p.Cluster, Plan: execution.Blueprint().Digest(), Operation: execution.ActiveOperation(), Key: step.Key, Native: "native-" + step.Kind + "-" + gatewayApp, Owner: step.Owner, Command: state.Digest(*stage.Command), Generation: stage.Result.Generation, Revision: stage.Result.Revision, Sequence: 1, At: 1 << 20, Applied: true, Healthy: true, Facts: execution.Facts()}
		o.Signature = ed25519.Sign(keys[step.Owner], deployment.ObservationBytes(o))
		if r := gatewayProgress(t, f, keys, step, "observe", &o, stamp); r.Code != state.Applied {
			t.Fatalf("observe %s %s: %+v", step.Kind, step.Key, r)
		}
	}
	return ""
}

// gatewayAdmitted asks what 0.1.2.27 denied: the consumer admission of every
// goal, the gateway's native permit and a new task start on each member.
func gatewayAdmitted(t *testing.T, p Policy, f *backupCoreFixture) error {
	projected, err := p.ProjectResources(f.s)
	if err != nil {
		return err
	}
	projected = p.readProjection(projected)
	for key, g := range projected.Goals {
		if err := admitIngressConsumers(projected, g); err != nil {
			return fmt.Errorf("consumer admission for %s: %w", key, err)
		}
		if g.Ingress != nil {
			o := f.s.Object(key)
			permit, err := p.NativePermit(f.s, g.Goal.Owner, NativeRequest{Source: deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision}})
			if err != nil || permit.Kind != "ingress" {
				return fmt.Errorf("native permit of %s: %v", key, err)
			}
		}
		if g.Goal.Kind == "task" {
			if err := admitIngressConsumers(projected, deployment.GoalResources{Goal: deployment.GoalCommand{Tenant: g.Goal.Tenant, Node: g.Goal.Node, Owner: g.Goal.Owner}}); err != nil {
				return fmt.Errorf("new task start on %s: %w", g.Goal.Node, err)
			}
		}
	}
	return nil
}

// Before an applied entry carries app-gateway-consumer the verdict is the
// 0.1.2.27 one (a replay of earlier entries sees it too); a permit read of a
// cluster that has the feature already admits.
func TestGatewayConsumerOldVerdictUntilAnEntryCarriesIt(t *testing.T) {
	f, _, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	if err := gatewayAdmitted(t, f.p, f); err == nil {
		t.Fatal("without the feature in the state the old refusal must stand")
	}
	if err := gatewayAdmitted(t, f.p.ForReads(true), f); err != nil {
		t.Fatalf("a read of a cluster with the feature must admit: %v", err)
	}
}

// Reports stamped with the feature (the sender does it once every member has
// it): the first applied one records it in the state, so the verdict is the
// new one for every later entry and for every replay, and the same plan
// executed without stamping keeps the old one.
func TestGatewayConsumerVerdictFollowsTheAppliedEntry(t *testing.T) {
	f, _, refused := gatewayRun(t, true, true)
	if refused != "" {
		t.Fatal(refused)
	}
	used, _ := f.s.FeaturesUsed()
	if !used.Has(buildinfo.AppGatewayConsumerV1) {
		t.Fatal("an applied entry carried the feature but the state does not record it")
	}
	if err := gatewayAdmitted(t, f.p, f); err != nil {
		t.Fatalf("after an applied entry with the feature: %v", err)
	}
	g, _, _ := gatewayRun(t, true, false)
	if used, _ := g.s.FeaturesUsed(); used.Has(buildinfo.AppGatewayConsumerV1) {
		t.Fatal("an unstamped run recorded the feature")
	}
	if err := gatewayAdmitted(t, g.p, g); err == nil {
		t.Fatal("the unstamped run must keep the 0.1.2.27 verdict")
	}
}

// A denied permit retried on the same committed state must not rebuild the
// resource projection (and with it every goal's consumer demand) each time.
func TestPermitRetriesOnOneStateBuildTheProjectionOnce(t *testing.T) {
	f, _, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	apps, _ := f.p.Apps(f.s)
	execution, _ := apps.Execution("tenant", gatewayApp)
	var key string
	for _, step := range execution.Steps() {
		if step.Kind == "ingress" {
			key = step.Key
		}
	}
	o := f.s.Object(key)
	g, err := f.p.ProjectResources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	owner := g.Goals[key].Goal.Owner
	request := NativeRequest{Source: deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision}}
	if _, err := f.p.NativePermit(f.s, owner, request); err == nil {
		t.Fatal("the 0.1.2.27 verdict must deny here")
	}
	before := ProjectionBuilds()
	for i := 0; i < 20; i++ {
		if _, err := f.p.NativePermit(f.s, owner, request); err == nil {
			t.Fatal("denial changed")
		}
	}
	if built := ProjectionBuilds() - before; built != 0 {
		t.Fatalf("20 retries at one state rebuilt the projection %d times", built)
	}
}

// gatewayOtherTenantAdmitted is the admission that every volume-ready, route
// change, managed task DNS write and native permit of ANOTHER app asks
// (admitIngressConsumers over the cluster-wide consumer usage), for a new
// consumer on node-a with room in its limits, while the gateway's ViaGrant
// goal is committed. The usage is not per app; the fixture has one tenant, so
// a second tenant's own limit is not exercised.
func gatewayOtherTenantAdmitted(t *testing.T, p Policy, f *backupCoreFixture) error {
	projected, err := p.ProjectResources(f.s)
	if err != nil {
		return err
	}
	projected = p.readProjection(projected)
	var owner [32]byte
	for _, g := range projected.Goals {
		if g.Goal.Kind == "task" {
			owner = g.Goal.Owner
		}
	}
	catalog, err := p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []string{"", "tenant"} {
		limit := tenancy.NodeLimit{Tenant: tenant, Node: "node-a", Owner: owner, Networks: 4, MaxConsumers: 8}
		var expected uint64
		if current, ok := projected.Resources.Quotas.Limit(tenant, "node-a"); ok {
			expected = current.Revision
			limit.Owner, limit.Capacity = current.Owner, current.Capacity
		}
		projected.Resources.Quotas, err = projected.Resources.Quotas.Set(catalog, "admin", expected, limit, projected.Resources.Networks)
		if err != nil {
			t.Fatal(err)
		}
	}
	return admitIngressConsumers(projected, deployment.GoalResources{Goal: deployment.GoalCommand{Tenant: "tenant", Node: "node-a", Owner: owner}})
}

func TestGatewayConsumerAnotherAppFollowsTheSameVerdict(t *testing.T) {
	g, _, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	if err := gatewayOtherTenantAdmitted(t, g.p, g); err == nil {
		t.Fatal("unstamped: another tenant's admission must keep the 0.1.2.27 refusal")
	}
	if err := gatewayOtherTenantAdmitted(t, g.p.ForReads(true), g); err != nil {
		t.Fatalf("a read of a cluster with the feature: %v", err)
	}
	f, _, refused := gatewayRun(t, true, true)
	if refused != "" {
		t.Fatal(refused)
	}
	if err := gatewayOtherTenantAdmitted(t, f.p, f); err != nil {
		t.Fatalf("after the switch: %v", err)
	}
}

// The hsim shape executed to the end: the gateway's own ViaGrant ingress goal
// is in the projection, and the list of ingresses shows it. The gateway node
// is not in the tenant's AllowedNodes (its domain permit places it there), and
// the list used to hide the row for that reason, for a system administrator
// too (hsim 2026-12-15: `ingress list --all` showed only the task node's row).
func TestGatewayViaGrantGoalIsListedAfterExecution(t *testing.T) {
	f, keys, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	projected, err := f.p.ProjectResources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	var key string
	for k, g := range projected.Goals {
		if g.Ingress != nil && g.Ingress.ViaGrant {
			if _, gateway := keys[g.Goal.Owner]; !gateway {
				t.Fatalf("the ViaGrant goal %s has an unknown owner", k)
			}
			key = k
		}
	}
	if key == "" {
		t.Fatal("the projection holds no ViaGrant ingress goal after the execution")
	}
	page, err := f.p.IngressPage(f.s, f.session, 2, IngressQuery{Tenant: "tenant", Part: "mappings"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Mappings) != 1 || page.Mappings[0].Key != key || !page.Mappings[0].Spec.ViaGrant {
		t.Fatalf("the list does not show the gateway's goal %s: %+v", key, page.Mappings)
	}
	// The gateway node answers the same read about itself, naming its own
	// node: that is where the row's running state comes from.
	node := page.Mappings[0].Node
	own, err := f.p.IngressPage(f.s, f.session, 2, IngressQuery{Tenant: "tenant", Key: key, Node: node, Part: "mappings"})
	if err != nil {
		t.Fatal("the gateway node refuses the tenant's read of its own goal:", err)
	}
	if len(own.Mappings) != 1 || own.Mappings[0].Key != key {
		t.Fatalf("the gateway node does not show its goal %s: %+v", key, own.Mappings)
	}
}

// Once an applied entry used app-ingress-defaults, a server's default node
// limit has the raised ingress budget; before it, and for a stored limit, the
// old one stays. A refusal names the node, the dimension and used against the
// limit.
func TestIngressDefaultsRaiseTheDefaultNodeLimitOnceAnEntryUsedThem(t *testing.T) {
	f, _, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	before, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if lim, ok := before.Quotas.Limit("", "node-b"); !ok || lim.MaxIngressRequests != 2048 || lim.IngressBufferBytes != 128<<20 {
		t.Fatalf("before the feature: %+v", lim)
	}
	gatewayWithIngressDefaults = true
	defer func() { gatewayWithIngressDefaults = false }()
	g, _, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	if used, _ := g.s.FeaturesUsed(); !used.Has(buildinfo.AppIngressDefaultsV1) {
		t.Fatal("the applied entry did not record app-ingress-defaults")
	}
	after, err := g.p.Resources(g.s)
	if err != nil {
		t.Fatal(err)
	}
	lim, ok := after.Quotas.Limit("", "node-b")
	if !ok || lim.MaxIngressRequests != 4096 || lim.IngressBufferBytes != 256<<20 || lim.MaxIngressInstances != 16 || lim.MaxIngressConnections != 16384 {
		t.Fatalf("after the feature: %+v", lim)
	}
	// A projection counts reservations, which is a change of the quotas:
	// the raised limit stays on it only with app-ingress-defaults-kept.
	projected := func(f *backupCoreFixture, s state.State) int {
		projection, err := f.p.ProjectResources(s)
		if err != nil {
			t.Fatal(err)
		}
		lim, ok := projection.Resources.Quotas.Limit("", "node-b")
		if !ok {
			t.Fatal("node-b has no limit")
		}
		return lim.MaxIngressRequests
	}
	if n := projected(g, g.s); n != 2048 {
		t.Fatal("without the feature the projection changed:", n)
	}
	gatewayWithIngressKept = true
	defer func() { gatewayWithIngressKept = false }()
	k, _, refused := gatewayRun(t, true, false)
	if refused != "" {
		t.Fatal(refused)
	}
	raw, err := state.Encode(k.s)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := state.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []state.State{k.s, restored} {
		if n := projected(k, s); n != 4096 {
			t.Fatal("with the feature the projection has", n)
		}
	}
}
