// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func portPermitFixture(t *testing.T) *backupCoreFixture {
	t.Helper()
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	return f
}

func TestPortPermitGrantAndRevoke(t *testing.T) {
	f := portPermitFixture(t)
	f.apply("pp-1", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 8000, Hi: 8100}, state.Applied)
	b, err := f.p.PortPermits(f.s)
	if err != nil || b.Revision != 1 || !b.Allows("tenant", "node-a", 8050) || b.Allows("tenant", "node-a", 8101) || b.Allows("tenant", "node-b", 8050) {
		t.Fatal(b, err)
	}
	f.apply("pp-2", RevokePortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 8000, Hi: 8100}, state.Applied)
	if b, err = f.p.PortPermits(f.s); err != nil || b.Revision != 2 || b.Allows("tenant", "node-a", 8050) {
		t.Fatal(b, err)
	}
}

func TestPortPermitRefusals(t *testing.T) {
	f := portPermitFixture(t)
	f.apply("pr-1", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 8000, Hi: 8100}, state.Applied)
	// A stale revision loses the compare-and-swap.
	f.apply("pr-2", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 9000, Hi: 9001}, state.ConditionFailed)
	// An overlap, an unknown tenant, an unknown node and a bad range are refused.
	f.apply("pr-3", GrantPortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 8100, Hi: 8200}, state.NotMet)
	f.apply("pr-4", GrantPortPermitAction, 1, PortPermitChange{Tenant: "nobody", Node: "node-a", Lo: 9000, Hi: 9001}, state.NotMet)
	f.apply("pr-5", GrantPortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-zz", Lo: 9000, Hi: 9001}, state.NotMet)
	f.apply("pr-6", GrantPortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 9001, Hi: 9000}, state.Invalid)
	f.apply("pr-7", RevokePortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 1, Hi: 2}, state.NotMet)
	b, err := f.p.PortPermits(f.s)
	if err != nil || b.Revision != 1 || len(b.Permits) != 1 || strings.Contains(PortPermitRefused, " ") {
		t.Fatal(b, err)
	}
}

func TestPortPermitNeedsAClusterManager(t *testing.T) {
	f := portPermitFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("pm-1", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 8000, Hi: 8100}, state.Forbidden)
}

func (f *backupCoreFixture) portPermitCommand(id, action string, expected uint64, payload any) state.Command {
	f.t.Helper()
	return f.portPermitCommandOn(id, action, expected, payload)
}

func (f *backupCoreFixture) portPermitCommandOn(id, action string, expected uint64, payload any) state.Command {
	f.t.Helper()
	raw, err := ChangeBytes(action, "admin", expected, payload)
	if err != nil {
		f.t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: id, RootRevision: f.s.Object(CommandKey(action)).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, err := op.SignedCommand()
	if err != nil {
		f.t.Fatal(err)
	}
	return cmd
}

// The committed text of a refusal is fixed and names no other tenant; the
// details (the tenant that holds the range, the expected and actual values)
// are in the explain text for the node's log.
func TestPortPermitRefusalTextIsFixedAndExplained(t *testing.T) {
	f := portPermitFixture(t)
	f.apply("px-1", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 8000, Hi: 8100}, state.Applied)

	cmd := f.portPermitCommand("px-2", GrantPortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 8050, Hi: 8200})
	_, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || r.Code != state.NotMet || r.Reason != "port permit: the range overlaps a grant on node node-a" {
		t.Fatal(r, err)
	}
	if why := f.p.ExplainPortPermit(f.s, cmd); !strings.Contains(why, "8050-8200") || !strings.Contains(why, "8000-8100") {
		t.Fatal("the overlap explanation names both ranges:", why)
	}

	stale := f.portPermitCommand("px-3", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 9000, Hi: 9001})
	if why := f.p.ExplainPortPermit(f.s, stale); !strings.Contains(why, "revision 1") || !strings.Contains(why, "expected 0") {
		t.Fatal("the CAS explanation gives both revisions:", why)
	}
	bad := f.portPermitCommand("px-4", GrantPortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 9, Hi: 3})
	if why := f.p.ExplainPortPermit(f.s, bad); !strings.Contains(why, "malformed") {
		t.Fatal(why)
	}
	missing := f.portPermitCommand("px-5", RevokePortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 1, Hi: 2})
	if why := f.p.ExplainPortPermit(f.s, missing); !strings.Contains(why, "8000-8100") {
		t.Fatal("the revoke explanation lists what the tenant holds:", why)
	}
	ok := f.portPermitCommand("px-6", GrantPortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 9000, Hi: 9001})
	if why := f.p.ExplainPortPermit(f.s, ok); !strings.Contains(why, "applies") {
		t.Fatal(why)
	}
}

// An administrator reads every grant; a tenant's reader only its own tenant's,
// and a reader who names no tenant is refused.
func TestIngressPagePortPermits(t *testing.T) {
	f := portPermitFixture(t)
	f.apply("pg-1", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 8000, Hi: 8100}, state.Applied)
	page, err := f.p.IngressPage(f.s, f.session, 2, IngressQuery{Part: "port-permits"})
	if err != nil || page.PortPermitRevision != 1 || len(page.PortPermits) != 1 || page.PortPermits[0] != (PortPermitView{Tenant: "tenant", Node: "node-a", Lo: 8000, Hi: 8100}) {
		t.Fatal(page.PortPermits, err)
	}
	if page, err = f.p.IngressPage(f.s, f.session, 2, IngressQuery{Part: "port-permits", Tenant: "nobody"}); err != nil && !errors.Is(err, access.ErrDenied) || len(page.PortPermits) != 0 {
		t.Fatal(page.PortPermits, err)
	}
	if page, err = f.p.IngressPage(f.s, f.session, 2, IngressQuery{Part: "port-permits", Node: "node-b"}); err != nil || len(page.PortPermits) != 0 {
		t.Fatal("a node filter hides other nodes:", page.PortPermits, err)
	}
	reader := f.session
	reader.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read}}}
	reader.Signature = ed25519.Sign(f.node, access.SessionBytes(reader))
	if _, err = f.p.IngressPage(f.s, reader, 2, IngressQuery{Part: "port-permits"}); !errors.Is(err, access.ErrDenied) {
		t.Fatal("a tenant reader without a tenant sees the cluster's grants:", err)
	}
	if page, err = f.p.IngressPage(f.s, reader, 2, IngressQuery{Part: "port-permits", Tenant: "tenant"}); err != nil || len(page.PortPermits) != 1 {
		t.Fatal(page.PortPermits, err)
	}
}
