// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/secrets"
)

// approvalPlanFixture is an app with no ingress on a server that committed
// its hardware, as every installed server has.
func approvalPlanFixture(t *testing.T) (*backupCoreFixture, buildinfo.Features, []byte) {
	t.Helper()
	f := gatewayDiffFixture(t)
	const gib = 1 << 30
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 5, RAM: 8 * gib, Swap: 4 * gib}, false); code != state.Applied {
		t.Fatal(code)
	}
	all, ok := buildinfo.NewFeatures(planningFeatures...)
	if !ok {
		t.Fatal("features")
	}
	doc, _, found := bytes.Cut(gatewayDiffDocument("node-a"), []byte("x-sfc:\n  ingress:"))
	if !found {
		t.Fatal("document")
	}
	return f, all, doc
}

func approvalPlan(t *testing.T, f *backupCoreFixture, doc []byte, r AppPlanRequest, opt AppPlanOptions) []byte {
	t.Helper()
	r.Document, r.Project, r.Deployment = doc, "gw", "deploy"
	raw, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", r, opt)
	if err != nil {
		t.Fatal("plan:", err)
	}
	return raw
}

// The approval planning before begin-app accepts the plan begin-app accepts:
// for a new app, and for an update of a running one.
func TestApprovalPlanOfAppWithoutIngress(t *testing.T) {
	f, all, doc := approvalPlanFixture(t)
	opt := AppPlanOptionsFor(all)
	raw := approvalPlan(t, f, doc, AppPlanRequest{}, opt)
	if b, err := deployment.DecodeBlueprint(raw); err != nil || !b.MemoryBudget() || b.GatewayApproval() || b.ReplaceAll() {
		t.Fatal("the plan is not the shape under test", err)
	}
	q := gatewayUploadRaw(t, f, raw)
	op, command := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
	current, err := f.p.Current(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := current.appApprovalBlueprintWith(f.s, f.session, 11, &op, nil, &opt); err != nil {
		t.Fatal("approval planning of a new app:", err)
	}
	command.Features = all
	applyDownCAS(t, f, command, state.Applied)
}

// A refused approval plan names what refused it and stays access.ErrDenied.
func TestApprovalPlanRefusalNamesTheCheck(t *testing.T) {
	f, all, doc := approvalPlanFixture(t)
	opt := AppPlanOptionsFor(all)
	q := gatewayUploadRaw(t, f, approvalPlan(t, f, doc, AppPlanRequest{}, opt))
	op, _ := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
	current, err := f.p.Current(f.s)
	if err != nil {
		t.Fatal(err)
	}
	older := opt
	older.MemoryBudget = false
	_, err = current.appApprovalBlueprintWith(f.s, f.session, 11, &op, nil, &older)
	var refused *ApprovalRefusal
	if !errors.As(err, &refused) || !errors.Is(err, access.ErrDenied) || !strings.Contains(refused.Reason, "plan differs") {
		t.Fatal(err)
	}
}

// The same for a second deploy of an app the cluster already holds.
func TestApprovalPlanOfRedeployWithoutIngress(t *testing.T) {
	f, all, doc := approvalPlanFixture(t)
	opt := AppPlanOptionsFor(all)
	q := gatewayUploadRaw(t, f, approvalPlan(t, f, doc, AppPlanRequest{}, opt))
	_, command := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
	command.Features = all
	applyDownCAS(t, f, command, state.Applied)
	raw := approvalPlan(t, f, doc, AppPlanRequest{}, opt)
	f.apply("gw-upload2", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: "gw", Deployment: "deploy", ID: "gw-up2", Length: len(raw), Digest: sha256.Sum256(raw)}, state.Applied)
	for i, at := 0, 0; at < len(raw); i, at = i+1, at+deployment.ArtifactPartBytes {
		f.apply("gw-p2-"+string(rune('a'+i)), "put-app-part", uint64(i+1), AppUploadPart{Tenant: "tenant", ID: "gw-up2", Index: i, Data: raw[at:min(len(raw), at+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	rev := a.entries[appKey("tenant", "gw")].Inventory.Revision()
	op, _ := signedBeginCAS(t, f, "gw-begin2", rev, f.s.Object(AppsKey).Revision, AppBegin{Tenant: "tenant", App: "gw", Deployment: "deploy", Upload: "gw-up2", Operation: "gw-op2"})
	current, err := f.p.Current(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := current.appApprovalBlueprintWith(f.s, f.session, 11, &op, nil, &opt); err != nil {
		t.Fatal("approval planning of an update:", err)
	}
}

// appSecretFixture is the approval plan fixture whose app gw reads the secret
// db of its own scope, written in the file as from.
func appSecretFixture(t *testing.T, from string) (*backupCoreFixture, buildinfo.Features, []byte) {
	t.Helper()
	f, all, _ := approvalPlanFixture(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageSecrets)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	revision := func() uint64 {
		v, err := f.p.Vault(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return v.Trees["tenant"].Revision()
	}
	if revision() == 0 {
		f.apply("app-secret-init", "vault-init", f.s.Object(VaultKey).Revision, VaultRealm{Realm: "tenant", Root: "root"}, state.Applied)
	}
	f.apply("app-secret", "vault-create", revision(), VaultObject{Realm: "tenant", Object: secrets.Object{ID: "a1--gw--db", Parent: "a1--gw", Kind: secrets.Secret, Reference: secrets.Reference{Profile: "values", Object: "tenant/db", Revision: 1, Keys: []string{"DB_PASSWORD"}}}}, state.Applied)
	return f, all, []byte(`name: gw
services:
  pg:
    image: docker.io/library/postgres@sha256:` + strings.Repeat("a", 64) + `
    cpus: '0.1'
    mem_limit: 16m
    secrets: [password]
    networks: {lan: {}}
    x-sfc: {node: node-a, secrets: {from: [` + from + `]}}
secrets:
  password: {x-sfc: {key: DB_PASSWORD}}
networks:
  lan: {external: true, name: services}
`)
}

// A plan holds the ID an app-scope secret was pinned to, and is compiled again
// from it for the approvals and by begin-app.
func TestAppScopeSecretPlanIsReadAgain(t *testing.T) {
	for _, from := range []string{"db", "app/db"} {
		t.Run(from, func(t *testing.T) {
			f, all, doc := appSecretFixture(t, from)
			opt := AppPlanOptionsFor(all)
			q := gatewayUploadRaw(t, f, approvalPlan(t, f, doc, AppPlanRequest{}, opt))
			op, command := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
			if _, err := f.p.PlanVaultApproval(f.s, f.session, 11, "tenant", VaultApprovalPlanRequest{Realm: "tenant", ID: "compose/x", Origin: &op}, opt); err != nil {
				t.Fatal("approval plan:", err)
			}
			// An entry that does not name the feature keeps its refusal.
			var without []buildinfo.Feature
			for _, v := range all.List() {
				if v != buildinfo.AppSecretScopePinsV1 {
					without = append(without, v)
				}
			}
			older := opt
			older.SecretScopePins = false
			_, err := f.p.PlanVaultApproval(f.s, f.session, 11, "tenant", VaultApprovalPlanRequest{Realm: "tenant", ID: "compose/x", Origin: &op}, older)
			var refused *ApprovalRefusal
			if !errors.As(err, &refused) || !strings.Contains(refused.Reason, "SECRET_NOT_FOUND") {
				t.Fatal("approval plan without the feature:", err)
			}
			command.Features = buildinfo.MustFeatures(without...)
			if _, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, command, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch); err != nil || result.Code == state.Applied {
				t.Fatal("begin-app without the feature:", result, err)
			}
			command.Features = all
			applyDownCAS(t, f, command, state.Applied)
			if !secretScopePinsUsed(f.s) {
				t.Fatal("the feature is not recorded as used")
			}
			// Later reads of the stored plan have no entry that names it.
			current, err := f.p.Current(f.s)
			if err != nil {
				t.Fatal(err)
			}
			apps, err := current.Apps(f.s)
			if err != nil || len(apps.Records()) != 1 {
				t.Fatal("the app after its deploy began:", err)
			}
		})
	}
}
