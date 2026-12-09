// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"errors"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/registry"
)

// Registry and image queries over the fixture's real loopback SFCP and SDK Raft: each
// reaches its handler through Params, and a session's tenant scope still
// decides who may read.
func TestRegistryQueriesActualWire(t *testing.T) {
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
	page, err := f.client.RegistryPage(f.ctx, f.peers[0], f.session, "tenant", "")
	if err != nil || page.RootRevision == 0 && len(page.Items) != 0 {
		t.Fatal("registries", err)
	}
	if _, err = f.client.ExternalRegistryPage(f.ctx, f.peers[0], f.session, "tenant", ""); err != nil {
		t.Fatal("external registries", err)
	}
	var refused *Error
	if _, err = f.client.RegistryPage(f.ctx, f.peers[0], f.session, "other", ""); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("another tenant's registries", err)
	}
	// The cluster page (tenant "") reaches the handler, which wants
	// cluster administration, instead of being refused before sending.
	if _, err = f.client.ExternalRegistryPage(f.ctx, f.peers[0], f.session, "", ""); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("cluster external registries without cluster administration", err)
	}
	if _, err = f.client.PlanRegistryMaintenance(f.ctx, f.peers[0], f.session, "tenant", control.RegistryMaintenanceQuery{Action: "gc-registry", ID: "private"}); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("maintenance plan with read only", err)
	}
	if d, err := f.client.QueryTenantDomains(f.ctx, f.peers[0], f.session, "tenant"); err != nil || len(d.Domains) != 0 {
		t.Fatal("tenant domains", d, err)
	}
	if _, err = f.client.QueryTenantDomains(f.ctx, f.peers[0], f.session, "other"); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("another tenant's domains", err)
	}
	if r, err := f.client.QueryHostRequests(f.ctx, f.peers[0], f.session, "tenant"); err != nil || len(r.Requests) != 0 {
		t.Fatal("tenant host requests", r, err)
	}
	if _, err = f.client.QueryHostRequests(f.ctx, f.peers[0], f.session, ""); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("every tenant's host requests without cluster administration", err)
	}
	if r, err := f.client.QueryTenantCertificates(f.ctx, f.peers[0], f.session, "tenant"); err != nil || len(r.Certificates) != 0 {
		t.Fatal("tenant certificates", r, err)
	}
	if _, err = f.client.QueryTenantCertificates(f.ctx, f.peers[0], f.session, "other"); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("another tenant's certificates", err)
	}
	if page, err := f.client.ImageUsages(f.ctx, f.peers[0], f.session, "tenant", control.ImageUsageQuery{}, ""); err != nil || page.Tenant != "tenant" {
		t.Fatal("image usages", err)
	}
	if _, err = f.client.ImageCacheStatus(f.ctx, f.peers[0], f.session, "missing-original"); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("image cache status without cluster administration", err)
	}
	if _, err = f.client.RegistryCredential(f.ctx, f.peers[0], f.session, api.RegistryCredentialQuery{Tenant: "tenant", ID: "missing", Actions: []string{"pull"}}); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("credential for a missing registry", err)
	}
	// Read alone may not pull: it learns nothing about the registry.
	if refused.Refusal != nil {
		t.Fatal("reason for a session that may not pull", refused.Refusal)
	}
	// A session that may deploy (pull) in the tenant is told it is missing.
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read, access.Deploy}}}
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if _, err = f.client.RegistryCredential(f.ctx, f.peers[0], f.session, api.RegistryCredentialQuery{Tenant: "tenant", ID: "missing", Actions: []string{"pull"}}); !errors.As(err, &refused) || refused.Code != "denied" || refused.Refusal == nil || refused.Refusal.Code != api.RefuseNotFound {
		t.Fatal("credential for a missing registry, may pull", err)
	}
}

// An existing registry that cannot serve says why, in the order an
// operator fixes it.
func TestRegistryNotRunningReasons(t *testing.T) {
	spec := registry.Specification{Enabled: true}
	ready := control.RegistryEntry{Revision: 3, Spec: spec, Active: &control.RegistryRun{SpecRevision: 3, Spec: spec}}
	if why := registryNotRunning(ready); why != "" {
		t.Fatal("ready registry", why)
	}
	cases := map[string]func(*control.RegistryEntry){
		"stopped":     func(e *control.RegistryEntry) { e.Spec.Enabled = false },
		"not started": func(e *control.RegistryEntry) { e.Active = nil },
		"draining":    func(e *control.RegistryEntry) { a := *e.Active; a.Draining = true; e.Active = &a },
		"not applied": func(e *control.RegistryEntry) { e.Revision = 4 },
	}
	for name, change := range cases {
		e := ready
		change(&e)
		if registryNotRunning(e) == "" {
			t.Error(name)
		}
	}
}

// The registry login decides permission before anything about the
// registry: a session that may not use it gets a bare denied whether the
// registry is missing, stopped or under maintenance, and an allowed session
// keeps the old answers (conflict while maintenance blocks push).
func TestRegistryCheckOrder(t *testing.T) {
	cases := []struct {
		name   string
		check  registryCheck
		code   string
		reason string
	}{
		{"missing, may pull", registryCheck{Readable: true}, "denied", api.RefuseNotFound},
		{"missing, may not pull", registryCheck{}, "denied", ""},
		{"not allowed, stopped and blocked", registryCheck{Known: true, NotRunning: "stopped", PushBlocked: true}, "denied", ""},
		{"not allowed, push blocked", registryCheck{Known: true, PushBlocked: true}, "denied", ""},
		{"allowed, stopped and blocked", registryCheck{Known: true, Authorized: true, NotRunning: "stopped", PushBlocked: true}, "denied", api.RefuseNotRunning},
		{"allowed, push blocked", registryCheck{Known: true, Authorized: true, PushBlocked: true}, "conflict", ""},
		{"allowed", registryCheck{Known: true, Authorized: true}, "ok", ""},
	}
	for _, c := range cases {
		code, why := c.check.verdict()
		if code != c.code || (why == nil) != (c.reason == "") || why != nil && why.Code != c.reason {
			t.Error(c.name, code, why)
		}
	}
}
