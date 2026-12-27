// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"gopkg.in/yaml.v3"
)

// writtenRequestsCD is the app source-app under CD whose running plan holds a
// line's written `requests`.
func writtenRequestsCD(t *testing.T) *backupCoreFixture {
	return gatewayCD(t, false, deployment.FeatureIngressDomainPermit, deployment.FeatureIngressGatewayGrant)
}

// gatewayCD runs the CD app source-app: its task on node-a and its address on
// node-b, planned with features. With withdraw the tenant does not hold node-b.
func gatewayCD(t *testing.T, withdraw bool, features ...string) *backupCoreFixture {
	_ = 0
	f := managedDNSTaskCoreFixture(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageCD)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	gateway := gatewayPortConfiguration(false)
	book, err := f.p.IngressManagement(f.s)
	if err != nil {
		t.Fatal(err)
	}
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{125}, 32))
	old, _ := book.NodeGateways("node-b")
	evidence := NodeGatewaysEvidence{Cluster: f.p.Cluster, Reporter: [32]byte(b.Public().(ed25519.PublicKey)), Node: "node-b", Request: "gateway-b", User: "admin", Key: f.session.Key, Epoch: f.s.ModuleEpoch(), At: 2, Previous: old.Configuration, Configuration: MergeNodeGateways(old.Configuration, &gateway.External, nil)}
	evidence.Signature = ed25519.Sign(b, NodeGatewaysEvidenceBytes(evidence))
	f.apply("gateway-b", "set-node-gateways", 0, NodeGatewaysChange{Node: "node-b", External: &gateway.External, Evidence: &evidence}, state.Applied)
	raw := fmt.Sprintf("name: source-app\nservices:\n  web:\n    image: docker.io/library/php@sha256:%s\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.1.2, aliases: [web]}}\n    x-sfc: {node: node-a}\nnetworks:\n  lan: {external: true, name: services}\n", strings.Repeat("a", 64))
	input, err := deployment.ParseApp([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	limits := deployment.DefaultRouteLimits
	limits.Requests, limits.RequestsGiven = 32, true
	input.Sfc.Ingress = &deployment.IngressDeclaration{Node: "node-b", Runtime: deployment.DefaultIngressRuntime,
		Routes: []deployment.IngressRouteDeclaration{{Host: "app.example.test", Path: "/", Service: "web", Port: 8080, HealthPath: "/readyz", Node: "node-b", Gateway: "external", Limits: &limits}}}
	input.Sfc.Delivery = &deployment.DeliveryDeclaration{}
	input.Sfc.Delivery.Enabled = true
	input.Sfc.Delivery.Source.Kind, input.Sfc.Delivery.Source.Repository, input.Sfc.Delivery.Source.Ref, input.Sfc.Delivery.Source.Path = "git", "https://git.sfc.test/team/app.git", "refs/heads/main", "app.yaml"
	input.Sfc.Delivery.Poll, input.Sfc.Delivery.Limits.Fetch, input.Sfc.Delivery.Limits.Bytes, input.Sfc.Delivery.Limits.Queued, input.Sfc.Delivery.Limits.Active = 60, 30, 4<<20, 1, 1
	input.Sfc.Delivery.Sync.Mode, input.Sfc.Delivery.Sync.Drift = "manual", "report"
	input.Sfc.Delivery.Runtime.Mode, input.Sfc.Delivery.Runtime.Expiry = "require-explicit-override", "manual-release"
	body, err := yaml.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	catalog, _ := f.p.Catalog(f.s)
	if withdraw {
		tenant, _ := catalog.Tenant("tenant")
		f.apply("withdraw-node-b", "set-nodes", tenant.Revision, NodeChangeTo("tenant", tenant.AllowedNodes, []string{"node-a"}), state.Applied)
		catalog, _ = f.p.Catalog(f.s)
	}
	planning, err := f.p.AppPlanning(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	planning.Project, planning.Deployment = "source-app", "deploy"
	for _, name := range features {
		planning.Features[name] = true
	}
	planning.Features[deployment.FeatureIngressRouteSet], planning.Features[deployment.FeatureIngressRouteRequests] = true, true
	planning.Gateways["node-b"] = gateway
	blueprint, err := deployment.CompileAppDocument(body, catalog, planning)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(AppBegin{Tenant: "tenant", App: "source-app", Deployment: "deploy", Upload: "mock-upload", Operation: "run-source-app"})
	origin := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: "accept-source-app", Change: Change{Schema: 1, Principal: "admin", Action: "begin-app", Payload: payload}}
	origin.Signature = ed25519.Sign(f.admin, OperationBytes(origin))
	command, err := origin.SignedCommand()
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := deployment.NewInventory(f.p.Cluster, "tenant", "source-app", "deploy")
	if err == nil {
		inventory, err = inventory.Begin(inventory.Revision(), catalog, planning, blueprint, "run-source-app", command.Actor, command.Epoch, false)
	}
	if err != nil {
		t.Fatal(err)
	}
	apps, _ := f.p.Apps(f.s)
	apps.entries[appKey("tenant", "source-app")] = appEntry{Inventory: inventory, Origin: origin}
	writes, code := f.p.appsCheckpoint(f.s, apps)
	if code != state.Applied {
		t.Fatal(code)
	}
	f.s, _, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "mock-accept-source-app", Key: AppsKey, Expected: f.s.Object(AppsKey).Revision, Value: "mock"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil {
		t.Fatal(err)
	}
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry := a.entries[appKey("tenant", "source-app")]
	e, _ := entry.Inventory.Execution()
	c, _ := f.p.Catalog(f.s)
	d, err := deployment.NewAcceptedDelivery(e.Blueprint(), entry.Inventory, c)
	if err != nil {
		t.Fatal(err)
	}
	entry.Delivery = &d
	a.entries[appKey("tenant", "source-app")] = entry
	writes, code = f.p.appsCheckpoint(f.s, a)
	if code != state.Applied {
		t.Fatal(code)
	}
	f.s, _, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "attach-source-fixture", Key: AppsKey, Expected: f.s.Object(AppsKey).Revision, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// A commit is planned with the line's written `requests` as the running plan
// is, so that a continuation after a stop compiles the same plan.
func TestACDCommitKeepsAWrittenRequests(t *testing.T) {
	f := writtenRequestsCD(t)
	a, _ := f.p.Apps(f.s)
	source0, ok := a.entries[appKey("tenant", "source-app")].Delivery.CandidateBlueprint()
	if !ok || source0.OriginalDocument() == nil {
		t.Fatal("no accepted file")
	}
	body := bytes.Replace(source0.OriginalDocument().Body, []byte("16m"), []byte("17m"), 1)
	receiveCommit(t, f, body)
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry := a.entries[appKey("tenant", "source-app")]
	plan, ok := entry.Delivery.CandidateBlueprint()
	if !ok {
		t.Fatal("no candidate", entry.Delivery.SourceError())
	}
	if !plan.CarriedFeatures()[deployment.FeatureIngressRouteRequests] {
		t.Fatalf("the commit's plan drops the written requests: %s", body)
	}
}

// receiveCommit reports body as the file of a new commit of source-app.
func receiveCommit(t *testing.T, f *backupCoreFixture, body []byte, carried ...bool) {
	t.Helper()
	deliveryControlProgress(t, f, AppDeliveryProgress{Action: "fetch"}, state.Applied)
	a, _ := f.p.Apps(f.s)
	d, _ := a.Delivery("tenant", "source-app")
	ticket, _ := d.FetchTicket()
	source := AppDeliveryInput{Ticket: ticket, Upload: "valid-git-input", Commit: strings.Repeat("2", 40)}
	begin := AppUploadBegin{Tenant: "tenant", App: "source-app", Deployment: "deploy", ID: source.Upload, Length: len(body), Digest: sha256.Sum256(body)}
	deliveryControlProgress(t, f, AppDeliveryProgress{Action: "input", Ticket: &ticket, Input: &source, Begin: &begin}, state.Applied)
	for index, at := 0, 0; at < len(body); index, at = index+1, at+deployment.ArtifactPartBytes {
		part := AppUploadPart{Tenant: "tenant", ID: source.Upload, Index: index, Data: body[at:min(at+deployment.ArtifactPartBytes, len(body))]}
		deliveryControlProgress(t, f, AppDeliveryProgress{Action: "part", Ticket: &ticket, Part: &part}, state.Applied)
	}
	deliveryControlProgress(t, f, AppDeliveryProgress{Action: "received", Ticket: &ticket, CarriedPlan: len(carried) != 0 && carried[0]}, state.Applied)
}

// A commit whose line writes more requests than the ingress serves is not
// taken, and the app says why.
func TestACDCommitOverTheRequestsLimitIsNotTaken(t *testing.T) {
	f := writtenRequestsCD(t)
	a, _ := f.p.Apps(f.s)
	accepted, ok := a.entries[appKey("tenant", "source-app")].Delivery.CandidateBlueprint()
	if !ok || accepted.OriginalDocument() == nil {
		t.Fatal("no accepted file")
	}
	body := bytes.Replace(accepted.OriginalDocument().Body, []byte("requests: 32"), []byte("requests: 1000"), 1)
	if bytes.Equal(body, accepted.OriginalDocument().Body) {
		t.Fatal("the file does not write requests", string(body))
	}
	candidate, _ := a.entries[appKey("tenant", "source-app")].Delivery.Candidate()
	receiveCommit(t, f, body)
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	d := a.entries[appKey("tenant", "source-app")].Delivery
	if now, _ := d.Candidate(); d.SourceError() != "requests-limit" || now != candidate {
		t.Fatal("taken", d.SourceError())
	}
}

// newCommit sends a commit that only changes the memory limit and returns the
// app's entry after it.
func newCommit(t *testing.T, f *backupCoreFixture, carried bool) appEntry {
	t.Helper()
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	accepted, ok := a.entries[appKey("tenant", "source-app")].Delivery.CandidateBlueprint()
	if !ok || accepted.OriginalDocument() == nil {
		t.Fatal("no accepted file")
	}
	receiveCommit(t, f, bytes.Replace(accepted.OriginalDocument().Body, []byte("16m"), []byte("17m"), 1), carried)
	if a, err = f.p.Apps(f.s); err != nil {
		t.Fatal(err)
	}
	return a.entries[appKey("tenant", "source-app")]
}

// An address on a server the tenant does not hold: without
// app-cd-carried-plan a commit is refused, with it the commit is planned as
// the running app is.
func TestACDCommitKeepsADomainPermit(t *testing.T) {
	for _, carried := range []bool{false, true} {
		entry := newCommit(t, gatewayCD(t, true, deployment.FeatureIngressDomainPermit, deployment.FeatureIngressGatewayGrant), carried)
		want := map[bool]string{false: "policy", true: ""}[carried]
		if got := entry.Delivery.SourceError(); got != want {
			t.Fatal(carried, "source error", got)
		}
		plan, _ := entry.Delivery.CandidateBlueprint()
		if carried && (!plan.DomainPermit() || !plan.CarriedFeatures()[deployment.FeatureCDCarriedPlan]) {
			t.Fatal("the candidate is not planned as the running app is")
		}
	}
}

// A gateway grant changes the steps: without app-cd-carried-plan the candidate
// of a commit is planned without it, so what is started again after the stop
// (which carries the running plan's grant) is another plan.
func TestACDCommitKeepsAGatewayGrant(t *testing.T) {
	for _, carried := range []bool{false, true} {
		f := gatewayCD(t, false, deployment.FeatureIngressGatewayGrant)
		entry := newCommit(t, f, carried)
		plan, ok := entry.Delivery.CandidateBlueprint()
		if !ok || entry.Delivery.SourceError() != "" || plan.GatewayGrant() != carried {
			t.Fatal(carried, entry.Delivery.SourceError(), ok)
		}
		c, ctx, err := f.p.appDeliveryAccess(f.s, entry)
		if err != nil {
			t.Fatal(err)
		}
		// A continuation carries the running plan.
		carryDomainPermit(&ctx, entry)
		_, err = entry.Delivery.RebaseCandidate(entry.Delivery.Revision(), c, ctx)
		if (err == nil) != carried {
			t.Fatal(carried, "the running plan's reading", err)
		}
		// With the feature it takes the candidate's own reading.
		carryReading(&ctx, plan)
		if _, err = entry.Delivery.RebaseCandidate(entry.Delivery.Revision(), c, ctx); err != nil {
			t.Fatal(carried, "the candidate's reading", err)
		}
		// A sync that names no feature takes a marked candidate as it was made.
		c, ctx, err = f.p.appDeliveryAccess(f.s, entry)
		if err != nil {
			t.Fatal(err)
		}
		carryForCandidate(&ctx, entry)
		if _, err = entry.Delivery.RebaseCandidate(entry.Delivery.Revision(), c, ctx); err != nil {
			t.Fatal(carried, "a sync of the candidate", err)
		}
	}
}

// --replace-all is asked for one deploy: a later commit of a CD app is not
// planned with it.
func TestACDCommitDoesNotCarryReplaceAll(t *testing.T) {
	for _, carried := range []bool{false, true} {
		f := gatewayCD(t, false, deployment.FeatureReplaceAll)
		apps, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		running, ok := apps.entries[appKey("tenant", "source-app")].Inventory.Execution()
		if !ok || !running.Blueprint().ReplaceAll() {
			t.Fatal("the running plan does not record ReplaceAll")
		}
		entry := newCommit(t, f, carried)
		plan, ok := entry.Delivery.CandidateBlueprint()
		if !ok || entry.Delivery.SourceError() != "" || plan.ReplaceAll() {
			t.Fatal(carried, entry.Delivery.SourceError(), ok, plan.ReplaceAll())
		}
	}
}

// A stopped app is started with its candidate's reading: a reading only the
// running plan recorded does not stay, and a marked candidate is read by its
// mark by an entry that does not name app-cd-carried-plan.
func TestACDContinueTakesTheCandidatesReading(t *testing.T) {
	recordedOnly := []string{deployment.FeatureRunOnceEdges, deployment.FeatureIngressNone, deployment.FeatureIngressRouteRequests, deployment.FeatureIngressLineClose, deployment.FeatureSurgeDependents}
	for _, marked := range []bool{false, true} {
		f := gatewayCD(t, false, deployment.FeatureIngressGatewayGrant)
		entry := newCommit(t, f, marked)
		plan, ok := entry.Delivery.CandidateBlueprint()
		if !ok {
			t.Fatal("no candidate", entry.Delivery.SourceError())
		}
		c, ctx, err := f.p.appDeliveryAccess(f.s, entry)
		if err != nil {
			t.Fatal(err)
		}
		carryDomainPermit(&ctx, entry)
		for _, name := range recordedOnly {
			ctx.Features[name] = true // as if the running plan had recorded it
		}
		carryForContinue(&ctx, plan, !marked)
		for _, name := range recordedOnly {
			if ctx.Features[name] != plan.CarriedFeatures()[name] {
				t.Fatal(marked, "the running plan's reading stays:", name)
			}
		}
		if _, err = entry.Delivery.RebaseCandidate(entry.Delivery.Revision(), c, ctx); err != nil {
			t.Fatal(marked, "the candidate is not continued", err)
		}
	}
}
