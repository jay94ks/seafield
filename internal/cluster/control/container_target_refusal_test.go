// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// A session that may read the tenant learns why no container was
// chosen: nothing matches yet, or the match has not started. Anyone
// else still gets only ErrDenied/ErrTarget.
func TestContainerSessionTargetSaysWhyNothingRuns(t *testing.T) {
	spec := containerops.SessionSpec{Kind: "exec", Exec: &containerops.ExecSpec{Argv: []string{"sh"}}}
	f, _ := fieldCASFixture(t)
	managedDNSTaskCoreProgress(t, f, "source-app", "bind-inputs", deployment.ResourceKey("task", "tenant", "source-app", "web"), nil)
	plan := ContainerSessionPlan{Session: f.session, Tenant: "tenant", Selection: containerops.Selection{App: "source-app", Service: "web"}, Spec: spec}
	if _, err := f.p.ContainerSessionTarget(f.s, plan, 11); !errors.Is(err, containerops.ErrNotRunning) || !errors.Is(err, containerops.ErrTarget) {
		t.Fatal("placed but not started", err)
	}
	plan.Selection.Service = "nope"
	if _, err := f.p.ContainerSessionTarget(f.s, plan, 11); !errors.Is(err, containerops.ErrNoService) || !errors.Is(err, containerops.ErrNoContainer) {
		t.Fatal("no such service", err)
	}
	other := f.session
	other.Scopes = []access.Scope{{Tenant: "other", Actions: []access.Action{access.Read, access.Deploy}}}
	other.Signature = ed25519.Sign(f.node, access.SessionBytes(other))
	plan.Session = other
	if _, err := f.p.ContainerSessionTarget(f.s, plan, 11); err == nil || errors.Is(err, containerops.ErrNoContainer) || errors.Is(err, containerops.ErrNotRunning) {
		t.Fatal("a session without the tenant learned why", err)
	}
}

func TestReadEgressTellsOnlyASystemAdminTheTenantIsMissing(t *testing.T) {
	f := newBackupCore(t)
	missing := EgressQuery{Scope: netpolicy.Scope{Tenant: "build"}}
	if _, err := f.p.ReadEgress(f.s, f.session, 2, missing); !errors.Is(err, ErrNoSuchTenant) || !errors.Is(err, access.ErrDenied) {
		t.Fatal("missing tenant", err)
	}
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	if _, err := f.p.ReadEgress(f.s, f.session, 2, missing); !errors.Is(err, access.ErrDenied) || errors.Is(err, ErrNoSuchTenant) {
		t.Fatal("a tenant-scoped session learned the tenant is missing", err)
	}
}
