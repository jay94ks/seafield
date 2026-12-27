// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
)

// Typed node and cluster queries over the fixture's real loopback SFCP and
// SDK Raft: each reaches its handler through Params and returns Data.
func TestTypedNodeQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = fullUserScopes()
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	// Only node-a serves users here; it answers as the leader.
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	node := f.peers[0].ID
	if plan, err := f.client.NodeRemovePlan(f.ctx, f.peers[0], f.session, node); err != nil || plan.Node != node {
		t.Fatal("remove plan", err)
	}
	if plan, err := f.client.NodeDemotePlan(f.ctx, f.peers[0], f.session, node); err != nil || plan.Node != node {
		t.Fatal("demote plan", err)
	}
	if page, err := f.client.TasksPage(f.ctx, f.peers[0], f.session, control.TaskSelection{}, ""); err != nil || page.RootRevision == 0 && len(page.Tasks) != 0 {
		t.Fatal("tasks", err)
	}
	plan, err := f.client.CompactPlan(f.ctx, f.peers[0], f.session, control.CompactSelection{Mode: "minimal", Retain: 1000})
	if err != nil || len(plan.Nodes) == 0 {
		t.Fatal("compact plan", err)
	}
	var refused *Error
	if _, err := f.client.CompactStatus(f.ctx, f.peers[0], f.session, api.CompactStatusQuery{Operation: "missing-original"}); !errors.As(err, &refused) || refused.Code == "ok" {
		t.Fatal("missing compaction original", err)
	}
	if _, err := f.client.NodeDrainStatus(f.ctx, f.peers[0], f.session, control.NodeDrainQuery{Node: node}); !errors.As(err, &refused) || refused.Code != "missing" {
		t.Fatal("drain status without a drain", err)
	}
}

// R09 2b over the real wire: members, node-invitation and the server shell
// reads take Params and return Data, and whoami reports the members and
// node-shell roots an operation on those books starts from.
func TestTypedMemberAndShellQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = fullUserScopes()
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	page, err := f.client.MemberPage(f.ctx, f.peers[0], f.session, "")
	if err != nil || len(page.Members) == 0 || page.Members[0].Peer.ID != f.peers[0].ID {
		t.Fatal("members", page, err)
	}
	who, err := f.client.Whoami(f.ctx, f.peers[0], f.session)
	if err != nil || who.Root(control.MembersKey) != page.RootRevision {
		t.Fatal("whoami members root", who.Roots, err)
	}
	if _, ok := who.Roots[control.NodeShellKey]; !ok {
		t.Fatal("whoami has no node-shell root", who.Roots)
	}
	if _, err := f.client.NodeShellPolicy(f.ctx, f.peers[0], f.session); err != nil {
		t.Fatal("node-shell-policy", err)
	}
	if sessions, err := f.client.NodeShellSessions(f.ctx, f.peers[0], f.session, ""); err != nil || sessions.Schema != 1 {
		t.Fatal("node-shell-sessions", err)
	}
	var refused *Error
	if _, err := f.client.NodeInvitation(f.ctx, f.peers[0], f.session, "never-added"); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("invitation of an unregistered server", err)
	}
	reader := f.session
	reader.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	reader.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(reader))
	if _, err := f.client.MemberPage(f.ctx, f.peers[0], reader, ""); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("members without cluster management", err)
	}
}

// The network reads (resources, network-dns-names, PublicRead) over the
// same real wire: a page comes back as Data, a foreign selector is refused.
func TestTypedNetworkQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = fullUserScopes()
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if page, err := f.client.Resources(f.ctx, f.peers[0], f.session, api.ResourcesQuery{}); err != nil || page.Index == 0 || len(page.Items) == 0 {
		t.Fatal("resources", page, err)
	}
	if page, err := f.client.PublicRead(f.ctx, f.peers[0], f.session, "route-endpoints", "tenant", control.PublicReadQuery{}, ""); err != nil || page.Method != "route-endpoints" || page.Tenant != "tenant" {
		t.Fatal("route-endpoints", page, err)
	}
	if _, err := f.client.NetworkDNSNames(f.ctx, f.peers[0], f.session, api.NetworkDNSNamesQuery{Tenant: "tenant", Network: "missing"}); err != nil {
		t.Fatal("dns names", err)
	}
	reader := f.session
	reader.Scopes = []access.Scope{{Tenant: "other", Actions: []access.Action{access.Read}}}
	reader.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(reader))
	var refused *Error
	if _, err := f.client.Resources(f.ctx, f.peers[0], reader, api.ResourcesQuery{Tenant: "tenant"}); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("resources of a tenant the session cannot read", err)
	}
	if _, err := f.client.PublicRead(f.ctx, f.peers[0], f.session, "network-users", "tenant", control.PublicReadQuery{Node: "node-a"}, ""); err == nil {
		t.Fatal("foreign selector sent")
	}
}

// ingresses and the tunnel reconnect reads over the same real wire: an
// ingress page from the owner observer, and refusals for a missing reconnect
// original and for a plan with no observations to plan from.
func TestTypedIngressAndTunnelQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = fullUserScopes()
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	f.service.IngressObserver = func(ctx context.Context, read control.IngressRead) (control.IngressPage, error) {
		view, err := f.engines[0].Read(ctx, true)
		if err != nil {
			return control.IngressPage{}, err
		}
		return f.service.Policy.IngressPage(view.State, read.Session, read.At, read.Query)
	}
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	page, err := f.client.Ingresses(f.ctx, f.peers[0], f.session, control.IngressQuery{Part: "mappings"})
	if err != nil || page.Schema != 1 || page.Index == 0 {
		t.Fatal("ingresses", page, err)
	}
	var refused *Error
	if _, err := f.client.TunnelReconnectStatus(f.ctx, f.peers[0], f.session, "missing-original"); !errors.As(err, &refused) || refused.Code != "conflict" {
		t.Fatal("reconnect status without an original", err)
	}
	if _, err := f.client.TunnelReconnectPlan(f.ctx, f.peers[0], f.session, f.peers[0].ID, f.peers[1].ID); !errors.As(err, &refused) || refused.Code == "ok" {
		t.Fatal("reconnect plan without observations", err)
	}
}

// lifecycles and lifecycle-source over the actual wire: the tenant's empty
// book pages with its revisions, and another tenant is denied.
func TestTypedLifecycleQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.ManageServices}}}
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	page, err := f.client.Lifecycles(f.ctx, f.peers[0], f.session, api.LifecyclesQuery{Tenant: "tenant"})
	if err != nil || len(page.Items) != 0 || page.Next != "" {
		t.Fatal("lifecycles", page, err)
	}
	var refused *Error
	if _, err := f.client.Lifecycles(f.ctx, f.peers[0], f.session, api.LifecyclesQuery{Tenant: "other"}); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("other tenant's lifecycles", err)
	}
	if _, err := f.client.LifecycleSource(f.ctx, f.peers[0], f.session, "other", "ready", 1); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("other tenant's lifecycle source", err)
	}
}

// cd-probe over the actual wire: the typed Params reach this server's prober
// with the Deploy permission checked first; another tenant never reaches it.
func TestTypedCDProbeActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Deploy}}}
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	probe := deployment.GitProbeRequest{App: "shop", Repository: "https://git.example/repo.git", Branch: "main", Path: "app.yaml", Credential: "installed"}
	var calls atomic.Int32 // the prober runs on the server's goroutine
	f.service.CDProber = func(_ context.Context, read control.CDProbeRead) (deployment.GitProbeResult, error) {
		calls.Add(1)
		if read.Tenant != "tenant" || read.Query != probe || read.Session.User != f.session.User {
			t.Error("probe read", read)
		}
		return deployment.GitProbeResult{Node: f.peers[0].ID, Commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Size: 42}, nil
	}
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, err := f.client.ProbeCD(f.ctx, f.peers[0], f.session, "tenant", probe)
	if err != nil || got.Size != 42 || got.Node != f.peers[0].ID || calls.Load() != 1 {
		t.Fatal("probe", got, err, calls.Load())
	}
	var refused *Error
	if _, err := f.client.ProbeCD(f.ctx, f.peers[0], f.session, "other", probe); !errors.As(err, &refused) || refused.Code != "denied" || calls.Load() != 1 {
		t.Fatal("other tenant's probe", err, calls.Load())
	}
}

// R09 5a over the actual wire: the apps reads take Params and return Data;
// another tenant is denied; a plan without Deploy is refused before
// planning, and a streamed plan header is refused for another tenant.
func TestTypedAppQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	page, err := f.client.AppPage(f.ctx, f.peers[0], f.session, "tenant", "")
	if err != nil || len(page.Items) != 0 || page.Next != "" || page.CatalogRevision == 0 {
		t.Fatal("apps", page, err)
	}
	uploads, err := f.client.AppUploadPage(f.ctx, f.peers[0], f.session, "tenant", "")
	if err != nil || len(uploads.Items) != 0 || uploads.RootRevision != page.RootRevision {
		t.Fatal("app uploads", uploads, err)
	}
	op, err := f.client.AppOperation(f.ctx, f.peers[0], f.session, "tenant", control.AppOperationRequest{App: "app", ID: "rollout"})
	if err != nil || op.Operation.Found || op.Operation.Tenant != "tenant" || op.RootRevision != page.RootRevision {
		t.Fatal("app operation", op, err)
	}
	var refused *Error
	if _, err := f.client.AppPage(f.ctx, f.peers[0], f.session, "other", ""); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("other tenant's apps", err)
	}
	if _, err := f.client.PlanApp(f.ctx, f.peers[0], f.session, "tenant", control.AppPlanRequest{Document: []byte("services: {}\n")}); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("plan without Deploy", err)
	}
	if _, err := f.client.StreamAppPlan(f.ctx, f.peers[0], f.session, "tenant", control.AppPlanRequest{Document: []byte("services: {}\n")}); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("streamed plan without Deploy", err)
	}
}

// R09 5b over the actual wire: the standalone and app source reads take
// Params and return Data; another tenant is denied; a standalone plan
// without Deploy is refused before planning.
func TestTypedAppSourceAndStandaloneQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	page, err := f.client.StandalonePage(f.ctx, f.peers[0], f.session, "tenant", "", "")
	if err != nil || len(page.Items) != 0 || page.ModuleEpoch == 0 {
		t.Fatal("standalone list", page, err)
	}
	var refused *Error
	if _, err := f.client.StandalonePage(f.ctx, f.peers[0], f.session, "other", "", ""); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("other tenant's standalones", err)
	}
	if _, err := f.client.AppRevisions(f.ctx, f.peers[0], f.session, "other", control.AppSourceSelection{App: "app"}, ""); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("other tenant's app revisions", err)
	}
	if _, err := f.client.AppDeliveryHistory(f.ctx, f.peers[0], f.session, "other", "app", ""); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("other tenant's CD history", err)
	}
	def := control.StandaloneDefinition{}
	if _, err := f.client.StandalonePlan(f.ctx, f.peers[0], f.session, "tenant", control.AppPlanRequest{Standalone: &def, Document: []byte("image: x\n")}); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("standalone plan without Deploy", err)
	}
}

func TestTypedTaskAndContainerQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	var refused *Error
	plan := control.TaskRestartQuery{Selection: containerops.Selection{App: "app", Service: "web"}}
	status := control.TaskRestartQuery{Selection: containerops.Selection{App: "app"}, Operation: "restart-1"}
	observe := containerops.Query{Schema: 1, Selection: containerops.Selection{App: "app", Service: "web"}, Kind: "top", MaxBytes: 16384}
	for name, err := range map[string]error{
		"plan":    second(f.client.PlanTaskRestart(f.ctx, f.peers[0], f.session, "other", plan)),
		"status":  second(f.client.TaskRestartStatus(f.ctx, f.peers[0], f.session, "other", status)),
		"observe": second(f.client.ObserveContainer(f.ctx, f.peers[0], f.session, "other", observe)),
	} {
		if !errors.As(err, &refused) || refused.Code != "denied" {
			t.Fatal("other tenant's "+name, err)
		}
	}
	// The tenant's own reads reach the typed run: no such task or operation.
	for name, err := range map[string]error{
		"plan":   second(f.client.PlanTaskRestart(f.ctx, f.peers[0], f.session, "tenant", plan)),
		"status": second(f.client.TaskRestartStatus(f.ctx, f.peers[0], f.session, "tenant", status)),
	} {
		if !errors.As(err, &refused) || refused.Code == "denied" {
			t.Fatal("own tenant "+name, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }
