// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/access"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/tenancy"
)

func approvalItem(t *testing.T, f *backupCoreFixture, tenant, key string, filter ApprovalFilter) (Approval, bool) {
	t.Helper()
	items, err := f.p.TenantApprovals(f.s, ApprovalReader{Session: f.session, At: 2}, tenant, filter)
	if err != nil {
		t.Fatal(err)
	}
	for i, a := range items {
		if i > 0 && items[i-1].Key() >= a.Key() {
			t.Fatal("items not sorted by key", items)
		}
		if a.Key() == key {
			return a, true
		}
	}
	return Approval{}, false
}

// sendApproval sends the item's own command with its own Revision, as the
// CLI and web do without knowing the kind.
func sendApproval(t *testing.T, f *backupCoreFixture, id string, cmd *ApprovalCommand, revision uint64, want state.Code) {
	t.Helper()
	if cmd == nil {
		t.Fatal(id, "no command")
	}
	managedDNSChange(t, f, id, cmd.Action, revision, json.RawMessage(cmd.Payload), want)
}

func TestApprovalsRouteWaitsOnEachSideInTurn(t *testing.T) {
	f, proposal := routeControlFixture(t)
	r, _ := f.p.Resources(f.s)
	managedDNSChange(t, f, "route-proposal", "propose-route", r.Networks.Revision(), proposal, state.Applied)
	key := ApprovalNetworkRoute + "/tenant/database"
	a, ok := approvalItem(t, f, "tenant", key, ApprovalFilter{})
	if !ok || a.State != ApprovalPending || !a.CanDecide || a.Deciders.Tenant != "tenant" || a.Approve == nil || a.Approve.Action != "approve-route" || a.Deny.Action != "withdraw-route" {
		t.Fatal("source side item", a, ok)
	}
	sendApproval(t, f, "approve-source", a.Approve, a.Revision, state.Applied)
	a, ok = approvalItem(t, f, "tenant", key, ApprovalFilter{})
	if !ok || a.CanDecide || a.Deciders.Tenant != "other" || a.Approve != nil {
		t.Fatal("source side after its approval", a, ok)
	}
	if _, ok := approvalItem(t, f, "tenant", key, ApprovalFilter{Mine: true}); ok {
		t.Fatal("mine kept an item the reader cannot decide")
	}
	b, ok := approvalItem(t, f, "other", key, ApprovalFilter{})
	if !ok || !b.CanDecide || b.Approve == nil {
		t.Fatal("destination side item", b, ok)
	}
	sendApproval(t, f, "approve-destination", b.Approve, b.Revision, state.Applied)
	if _, ok := approvalItem(t, f, "other", key, ApprovalFilter{}); ok {
		t.Fatal("active route still pending")
	}
	if a, ok := approvalItem(t, f, "other", key, ApprovalFilter{States: []string{ApprovalApproved}}); !ok || a.CanDecide || a.Waiting != nil {
		t.Fatal("approved route", a, ok)
	}
	if _, ok := approvalItem(t, f, "other", key, ApprovalFilter{Kinds: []string{ApprovalVirtualBridge}, States: []string{ApprovalApproved}}); ok {
		t.Fatal("kind filter ignored")
	}
}

func TestApprovalsBridgeWaitsOnSideB(t *testing.T) {
	f, _ := routeControlFixture(t)
	r, _ := f.p.Resources(f.s)
	managedDNSChange(t, f, "inbound-on", "set-network-toggle", r.Networks.Revision(), NetworkToggleSet{Tenant: "other", Name: "dest", Toggle: tenancy.ToggleBridgeInbound, On: true}, state.Applied)
	r, _ = f.p.Resources(f.s)
	proposal := BridgeProposal{ID: "link", A: tenancy.BridgeEnd{Tenant: "tenant", Network: "services"}, B: tenancy.BridgeEnd{Tenant: "other", Network: "dest"}}
	managedDNSChange(t, f, "bridge-create", "create-virtual-bridge", r.Networks.Revision(), proposal, state.Applied)
	key := ApprovalVirtualBridge + "/tenant/link"
	a, ok := approvalItem(t, f, "tenant", key, ApprovalFilter{})
	if !ok || a.State != ApprovalPending || a.CanDecide || a.Deciders.Tenant != "other" || a.Approve != nil {
		t.Fatal("side A item", a, ok)
	}
	b, ok := approvalItem(t, f, "other", key, ApprovalFilter{Mine: true})
	if !ok || !b.CanDecide || b.Approve.Action != "approve-virtual-bridge" || b.Deny.Action != "close-virtual-bridge" {
		t.Fatal("side B item", b, ok)
	}
	sendApproval(t, f, "bridge-approve", b.Approve, b.Revision+1, state.ConditionFailed)
	sendApproval(t, f, "bridge-approve-current", b.Approve, b.Revision, state.Applied)
	if a, ok := approvalItem(t, f, "other", key, ApprovalFilter{States: []string{ApprovalApproved}}); !ok || a.Decision == nil {
		t.Fatal("open bridge", a, ok)
	}
}

func TestApprovalFilterValid(t *testing.T) {
	if !(ApprovalFilter{}).Valid() || !(ApprovalFilter{Kinds: []string{ApprovalSecretGroup}, States: []string{ApprovalDenied}}).Valid() {
		t.Fatal("known words refused")
	}
	if (ApprovalFilter{Kinds: []string{"ai-change"}}).Valid() || (ApprovalFilter{States: []string{"waiting"}}).Valid() {
		t.Fatal("unknown word accepted")
	}
	if !(ApprovalFilter{}).keeps(Approval{State: ApprovalPending}) || (ApprovalFilter{}).keeps(Approval{State: ApprovalApproved}) {
		t.Fatal("default is pending only")
	}
}

// The CD fixture's candidate already runs (InSync), so a waiting row is
// made from it: the item must carry exactly the decision cd approve sends.
func TestApprovalsCDCandidateCarriesTheDecision(t *testing.T) {
	f, _ := fieldCASFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read, access.ManageCD}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	r := ApprovalReader{Session: f.session, At: 10}
	if items, err := f.p.TenantApprovals(f.s, r, "tenant", ApprovalFilter{}); err != nil || len(items) != 0 {
		t.Fatal("an InSync candidate waits", items, err)
	}
	p, _ := f.p.Current(f.s)
	apps, _ := p.Apps(f.s)
	c, _ := p.Catalog(f.s)
	rows, _, err := apps.ObservedPage(c, f.session.User, "tenant", "", 10)
	if err != nil || len(rows) == 0 {
		t.Fatal(rows, err)
	}
	row := rows[0]
	p.ObserveAppCD(f.s, apps, c, &row, 10)
	row.CD.Status.Operation = "AwaitingApproval"
	a, ok := p.cdApproval(f.s, c, r, apps, row)
	want, _ := signedCDDecision(t, f, "cd-approve", "compare", false)
	if !ok || a.Kind != ApprovalCDCandidate || a.State != ApprovalPending || !a.CanDecide || a.Approve == nil || a.Approve.Action != "cd-approve" || a.Deny.Action != "cd-reject" || a.Revision != want.Change.Expected || !bytes.Equal(a.Approve.Payload, want.Change.Payload) || a.Scope.Level != "app" {
		t.Fatal("cd item", a, ok)
	}
	row.CD.Blocked = "group-approval"
	g, ok := p.cdApproval(f.s, c, r, apps, row)
	if !ok || g.Kind != ApprovalSecretGroup || g.Proof != "password" || g.Approve != nil || g.ID != a.ID {
		t.Fatal("secret group item", g, ok)
	}
	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	row.CD.Blocked = ""
	if a, ok := p.cdApproval(f.s, c, ApprovalReader{Session: f.session, At: 10}, apps, row); !ok || a.CanDecide || a.Approve != nil {
		t.Fatal("a reader without ManageCD decides", a, ok)
	}
}
