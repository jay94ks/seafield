// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
)

// gatewayDiffFixture is the lab shape: the tenant holds only node-a and
// node-b is a member with its own signed gateway listener.
func gatewayDiffFixture(t *testing.T) *backupCoreFixture {
	t.Helper()
	f, _ := gatewayDiffFixtureWithKey(t)
	return f
}

// gatewayDiffFixtureWithKey also returns node-b's key (the gateway-only node).
func gatewayDiffFixtureWithKey(t *testing.T) (*backupCoreFixture, ed25519.PrivateKey) {
	t.Helper()
	return gatewayDiffFixtureOnly(t, false)
}

// gatewayDiffFixtureOnly with onlyA makes node-b the hsim shape: a member the
// tenant never listed, on the node default limit.
func gatewayDiffFixtureOnly(t *testing.T, onlyA bool) (*backupCoreFixture, ed25519.PrivateKey) {
	t.Helper()
	f, b, _ := managedDNSProjectionFixtureWith(t, onlyA)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.Deploy)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	for _, scope := range []string{"", "tenant"} {
		resources, _ := f.p.Resources(f.s)
		limit, _ := resources.Quotas.Limit(scope, "node-a")
		expected := limit.Revision
		limit.Revision = 0
		limit.Capacity.CPU, limit.Capacity.Memory = 4e9, 256<<20
		f.apply("gw-quota-"+scope, "set-node-quota", expected, limit, state.Applied)
	}
	for _, scope := range []string{"", "tenant"} {
		if onlyA {
			break
		}
		resources, _ := f.p.Resources(f.s)
		limit, _ := resources.Quotas.Limit(scope, "node-b")
		expected := limit.Revision
		limit.Revision = 0
		limit.MaxIngressInstances, limit.MaxIngressListeners, limit.MaxIngressRequests, limit.MaxIngressConnections, limit.IngressBufferBytes = 16, 64, 2048, 16384, 128<<20
		f.apply("gw-quota-b-"+scope, "set-node-quota", expected, limit, state.Applied)
	}
	setNodeGateways(t, f, "node-b", b)
	catalog, _ := f.p.Catalog(f.s)
	tenant, _ := catalog.Tenant("tenant")
	if !onlyA {
		f.apply("gw-withdraw-b", "set-nodes", tenant.Revision, NodeChangeTo("tenant", tenant.AllowedNodes, []string{"node-a"}), state.Applied)
	}
	return f, b
}

// setNodeGateways gives node name (whose key is key) its signed external and
// local gateway listeners, the way `sfcli node gateway set` does.
func setNodeGateways(t *testing.T, f *backupCoreFixture, name string, key ed25519.PrivateKey) {
	t.Helper()
	setNodeGatewaysWith(t, f, name, key, gatewayPortConfiguration(false))
}

// setNodeGatewaysWith is setNodeGateways with the configuration to commit,
// replacing an earlier one of the node.
func setNodeGatewaysWith(t *testing.T, f *backupCoreFixture, name string, key ed25519.PrivateKey, configuration ingress.GatewayConfiguration) {
	t.Helper()
	book, err := f.p.IngressManagement(f.s)
	if err != nil {
		t.Fatal(err)
	}
	previous, _ := book.NodeGateways(name)
	id := fmt.Sprintf("gateway-%s-%d", name, previous.Revision)
	evidence := NodeGatewaysEvidence{Cluster: f.p.Cluster, Reporter: [32]byte(key.Public().(ed25519.PublicKey)), Node: name, Request: id, User: "admin", Key: f.session.Key, Epoch: f.s.ModuleEpoch(), Expected: previous.Revision, At: 2, Previous: previous.Configuration, Configuration: configuration}
	evidence.Signature = ed25519.Sign(key, NodeGatewaysEvidenceBytes(evidence))
	q := NodeGatewaysChange{Node: name, External: &configuration.External, Local: &configuration.Local, Evidence: &evidence}
	raw, err := ChangeBytes("set-node-gateways", "admin", previous.Revision, q)
	if err != nil {
		t.Fatal(err)
	}
	var change Change
	if err = json.Unmarshal(raw, &change); err != nil {
		t.Fatal(err)
	}
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: id, RootRevision: f.s.Object(IngressManagementKey).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	command, err := op.SignedCommand()
	if err != nil {
		t.Fatal(err)
	}
	next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, command, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || result.Code != state.Applied {
		t.Fatal("gateway of "+name, result, err)
	}
	f.s = next
}

func gatewayDiffDocument(taskNode string) []byte {
	return []byte(fmt.Sprintf("name: gw\nservices:\n  web:\n    image: docker.io/library/php@sha256:%s\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.1.40, aliases: [gw]}}\n    x-sfc: {node: %s}\nnetworks:\n  lan: {external: true, name: services}\nx-sfc:\n  ingress:\n  - node: node-b\n    host: gw.example.test\n    path: /\n    service: web\n    port: 8080\n    gateway: external\n", string(bytes.Repeat([]byte{'a'}, 64)), taskNode))
}

// The hsim shape end to end: the tenant holds node-a, the route is on
// gateway-only node-b. The diff passes with the features; a Task on node-b is
// still denied.
func TestDiffOfGatewayOnlyNodeEndToEnd(t *testing.T) {
	f := gatewayDiffFixture(t)
	opts := AppPlanOptions{IngressDomainPermit: true, IngressGatewayGrant: true, GatewayStepNode: true}
	req := AppPlanRequest{Document: gatewayDiffDocument("node-a"), Project: "gw", Deployment: "deploy", Diff: true}
	if _, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", req, opts); err != nil {
		t.Fatal("diff of a gateway-only node refused:", err)
	}
	req.Document = gatewayDiffDocument("node-b")
	if _, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", req, opts); err == nil {
		t.Fatal("a Task on the gateway node was accepted")
	} else if !errors.Is(err, access.ErrDenied) && !strings.Contains(err.Error(), "NODE_ADMISSION_REQUIRED") {
		t.Fatal("refused, but neither denied nor NODE_ADMISSION_REQUIRED:", err)
	}
}

// gatewayDeployFeatures is every gateway feature the hsim shape needs.
func gatewayDeployFeatures(t *testing.T, approval bool) (buildinfo.Features, AppPlanOptions) {
	t.Helper()
	return gatewayDeployFeaturesWith(t, approval, false)
}

// gatewayDeployFeaturesWith adds app-gateway-backend-grant when grant is set.
func gatewayDeployFeaturesWith(t *testing.T, approval, grant bool) (buildinfo.Features, AppPlanOptions) {
	t.Helper()
	list := []buildinfo.Feature{buildinfo.AppIngressDomainPermitV1, buildinfo.AppIngressGatewayGrantV1, buildinfo.AppGatewayStepNodeV1}
	opts := AppPlanOptions{IngressDomainPermit: true, IngressGatewayGrant: true, GatewayStepNode: true}
	if approval {
		list, opts.GatewayApproval = append(list, buildinfo.AppGatewayApprovalV1), true
	}
	if grant {
		list, opts.GatewayBackendGrant = append(list, buildinfo.AppGatewayBackendGrantV1), true
	}
	if gatewayWithIngressDefaults {
		list, opts.IngressDefaults = append(list, buildinfo.AppIngressDefaultsV1), true
	}
	features, ok := buildinfo.NewFeatures(list...)
	if !ok {
		t.Fatal("features")
	}
	return features, opts
}

// gatewayWithIngressDefaults makes the next gatewayDeployFeaturesWith plan
// with app-ingress-defaults (a test sets it and restores it).
var gatewayWithIngressDefaults bool

// gatewayUpload plans the document like `sfcli app deploy` and uploads the plan.
func gatewayUpload(t *testing.T, f *backupCoreFixture, opts AppPlanOptions) AppBegin {
	t.Helper()
	raw, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: gatewayDiffDocument("node-a"), Project: "gw", Deployment: "deploy"}, opts)
	if err != nil {
		t.Fatal("plan:", err)
	}
	f.apply("gw-upload", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: "gw", Deployment: "deploy", ID: "gw-up", Length: len(raw), Digest: sha256.Sum256(raw)}, state.Applied)
	for index, start := 0, 0; start < len(raw); index, start = index+1, start+deployment.ArtifactPartBytes {
		f.apply(fmt.Sprintf("gw-part-%d", index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: "gw-up", Index: index, Data: raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	return AppBegin{Tenant: "tenant", App: "gw", Deployment: "deploy", Upload: "gw-up", Operation: "gw-op"}
}

// The deploy path of `sfcli app deploy` on the hsim shape: Group approval
// planning (before begin-app) judges the plan with the verdicts it recorded,
// then begin-app is applied.
func TestDeployOfGatewayOnlyNodeEndToEnd(t *testing.T) {
	for _, approval := range []bool{false, true} {
		f := gatewayDiffFixture(t)
		features, opts := gatewayDeployFeatures(t, approval)
		q := gatewayUpload(t, f, opts)
		op, command := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
		current, err := f.p.Current(f.s)
		if err != nil {
			t.Fatal(err)
		}
		_, err = current.appApprovalBlueprintFor(f.s, f.session, 11, &op, nil)
		if !approval {
			// Today's verdict: a plan that did not record the approval feature
			// is recompiled with no gateway verdicts and refused.
			if !errors.Is(err, access.ErrDenied) {
				t.Fatal("without app-gateway-approval the pre-begin approval planning is not refused:", err)
			}
			continue
		}
		if err != nil {
			t.Fatal("pre-begin approval planning of a gateway plan refused:", err)
		}
		command.Features = features
		applyDownCAS(t, f, command, state.Applied)
		a, _ := f.p.Apps(f.s)
		e, ok := a.Execution("tenant", "gw")
		if !ok || !e.Blueprint().GatewayStep() || !e.Blueprint().GatewayApproval() {
			t.Fatal("begin-app did not accept the gateway plan with its records")
		}
	}
}

// A plan that records the approval feature is refused by an entry that does not
// name it (a build or cluster without the feature).
func TestBeginOfGatewayApprovalPlanNeedsTheFeature(t *testing.T) {
	f := gatewayDiffFixture(t)
	features, opts := gatewayDeployFeatures(t, true)
	q := gatewayUpload(t, f, opts)
	_, command := signedBeginCAS(t, f, "gw-begin", 0, f.s.Object(AppsKey).Revision, q)
	list := features.List()
	without, _ := buildinfo.NewFeatures(slices.DeleteFunc(slices.Clone(list), func(x buildinfo.Feature) bool { return x == buildinfo.AppGatewayApprovalV1 })...)
	command.Features = without
	applyDownCAS(t, f, command, state.Invalid)
}
