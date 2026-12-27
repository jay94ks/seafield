// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/secrets"
)

func retireEmptyTenant(t *testing.T, f *backupCoreFixture, operation string) {
	t.Helper()
	q := TenantRetirementSelection{Tenant: "gone", Operation: operation}
	row := func() access.Tenant {
		c, _ := f.p.Catalog(f.s)
		v, _ := c.Tenant("gone")
		return v
	}
	f.apply(operation+"-begin", "begin-tenant-retirement", row().Revision, q, state.Applied)
	original := row().Retirement
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	proof := access.TenantReport{Cluster: f.p.Cluster, Tenant: "gone", Operation: operation, Node: "node-a", Owner: owner, StartedRevision: original.StartedRevision, InventoryHash: original.InventoryHash, OwnersHash: original.OwnersHash, Sequence: 1, Quiesced: true}
	proof.Signature = ed25519.Sign(f.node, access.TenantReportBytes(proof))
	raw, _ := json.Marshal(TenantRetirementReport{Schema: 1, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(CatalogKey).Revision, Proof: proof})
	command, err := f.p.ResolveTenantRetirementReport(f.s, owner, raw)
	if err != nil {
		t.Fatal(err)
	}
	next, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, command, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != state.Applied {
		t.Fatal("owner closure", result, err)
	}
	f.s = next
	f.apply(operation+"-finish", "finish-tenant-retirement", row().Revision, q, state.Applied)
}

func TestDeletedTenantNameIsUsedAgain(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageVolumes, access.ManageCluster, access.ManageNetwork, access.ManageMembers}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("first-create", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	f.apply("grant", RootGrantAction, 0, RootGrantDelta{Grant: []RootGrant{{Node: "node-a", Tenants: []string{"gone"}}}}, state.Applied)
	retireEmptyTenant(t, f, "first")

	// An entry without the feature is refused as before.
	f.apply("unnamed", "create-tenant", 0, TenantID{ID: "gone"}, state.ConditionFailed)
	f.reuse, f.at = true, 10
	f.apply("again", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)

	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	row, _ := c.Tenant("gone")
	if row.Phase != access.TenantActive || row.Since != 10 || row.Retirement != nil || len(row.AllowedNodes) != 0 {
		t.Fatal("the new tenant does not start empty", row)
	}
	grants, err := f.p.RootGrants(f.s)
	if err != nil || len(grants.Tenants("node-a")) != 0 {
		t.Fatal("the new tenant has the old one's root grant", grants, err)
	}
	if err := f.p.validateTenantRetirements(f.s); err != nil {
		t.Fatal(err)
	}

	// A request signed before the name was taken again acts on nothing of
	// the new tenant: by its tenant scope, or named in a cluster change.
	f.reuse, f.at = false, 9
	f.apply("old-grant", RootGrantAction, grants.Revision, RootGrantDelta{Grant: []RootGrant{{Node: "node-a", Tenants: []string{"gone"}}}}, state.NotMet)
	f.apply("old-member", "set-membership", 0, access.Membership{User: "admin", Tenant: "gone", Enabled: true}, state.NotMet)
	if c.SignedBefore("gone", 9) == nil || c.SignedBefore("gone", 10) != nil || c.SignedBefore("tenant", 9) != nil {
		t.Fatal("the time rule")
	}
	f.at = 10
	f.apply("new-grant", RootGrantAction, grants.Revision, RootGrantDelta{Grant: []RootGrant{{Node: "node-a", Tenants: []string{"gone"}}}}, state.Applied)

	// A second life keeps both lives' evidence apart.
	q := TenantRetirementSelection{Tenant: "gone", Operation: "first"}
	row, _ = c.Tenant("gone")
	f.apply("reused-operation", "begin-tenant-retirement", row.Revision, q, state.Invalid)
	retireEmptyTenant(t, f, "second")
	f.reuse, f.at = true, 20
	f.apply("third", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	c, _ = f.p.Catalog(f.s)
	row, _ = c.Tenant("gone")
	grants, err = f.p.RootGrants(f.s)
	if row.Since != 20 || err != nil || len(grants.Tenants("node-a")) != 0 {
		t.Fatal(row, grants, err)
	}
}

// The vault tree of the old tenant goes, and the next one of the name starts
// above it: no generation or write epoch of the old life comes back.
func TestReusedTenantNameStartsItsVaultAboveTheOldOne(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageVolumes, access.ManageCluster, access.ManageSecrets, access.ManageMembers}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("first-create", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	f.apply("vault", "vault-init", 0, VaultRealm{Realm: "gone", Root: "root"}, state.Applied)
	tree := func() (secrets.Tree, bool) {
		v, err := f.p.Vault(f.s)
		if err != nil {
			t.Fatal(err)
		}
		tree, ok := v.Trees["gone"]
		return tree, ok
	}
	first, _ := tree()
	retireEmptyTenant(t, f, "first")
	f.reuse, f.at = true, 10
	f.apply("again", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	if _, ok := tree(); ok {
		t.Fatal("the new tenant has the old vault")
	}
	f.reuse = false
	f.apply("vault-again", "vault-init", 0, VaultRealm{Realm: "gone", Root: "root"}, state.Applied)
	next, ok := tree()
	root, _ := next.Object("root")
	if !ok || next.Revision() <= first.Revision() || next.WriteEpoch() <= first.WriteEpoch() || root.Generation <= first.Revision() {
		t.Fatal(next.Revision(), first.Revision(), next.WriteEpoch(), first.WriteEpoch(), root)
	}
}

// Only the keys the create writes are admitted: a book that holds another
// tenant's rows and none of the reused name is not.
func TestTenantReuseAdmitsOnlyItsOwnWrites(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("make", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	f.apply("other", EgressAction, 0, EgressChange{Scope: netpolicy.Scope{Tenant: "tenant"}, Change: netpolicy.Change{Deny: &netpolicy.ListDelta{Add: []string{"*.ads.example"}}}}, state.Applied)
	retireEmptyTenant(t, f, "first")

	raw, err := ChangeBytes("create-tenant", "admin", 0, TenantID{ID: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	c, _ := f.p.Catalog(f.s)
	v, _ := c.Tenant("gone")
	change.Expected = v.Revision
	op := UserOperation{Schema: 1, Session: f.session, At: 10, Epoch: f.s.ModuleEpoch(), RequestID: "again", RootRevision: f.s.Object(CatalogKey).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, err := op.SignedCommand()
	if err != nil {
		t.Fatal(err)
	}
	reuse, _ := buildinfo.NewFeatures(buildinfo.AppTenantNameReuseV1)
	cmd.Features, _ = f.p.CommandFeatures(op, f.s, reuse)
	if !f.p.reusesTenantName(c, cmd, change) {
		t.Fatal("the entry does not name the feature")
	}
	if f.p.AdmitAppPatch(f.s, cmd, []string{EgressKey}) {
		t.Fatal("another tenant's book was admitted")
	}
}

// Records older than a reused tenant are hidden from everyone but a system
// administrator.
func TestEarlierTenantHistoryIsForSystemAdministrators(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("make", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	retireEmptyTenant(t, f, "first")
	f.reuse, f.at = true, 10
	f.apply("again", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)

	since := func(s access.Session) int64 {
		v, err := f.p.EarlierTenantSince(f.s, s, 10, "gone")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if since(f.session) != 0 {
		t.Fatal("hidden from a system administrator")
	}
	manager := f.session
	manager.Scopes = []access.Scope{{Tenant: "gone", Actions: []access.Action{access.Read}}}
	manager.Signature = ed25519.Sign(f.node, access.SessionBytes(manager))
	if since(manager) != 10 {
		t.Fatal("a manager sees the earlier tenant", since(manager))
	}
	entry := appEntry{
		Versions:  []appVersion{{AppRevisionView: AppRevisionView{Revision: 1, AcceptedAt: 9}}, {AppRevisionView: AppRevisionView{Revision: 2, AcceptedAt: 10}}},
		CDHistory: []AppCDHistoryRecord{{Sequence: 1, PlannedAt: 9, CompletedAt: 9}, {Sequence: 2, PlannedAt: 11}},
	}
	seen := withoutEarlierHistory(entry, since(manager))
	if len(seen.Versions) != 1 || seen.Versions[0].Revision != 2 || len(seen.CDHistory) != 1 || seen.CDHistory[0].Sequence != 2 {
		t.Fatal(seen.Versions, seen.CDHistory)
	}
	if len(entry.Versions) != 2 || entry.Versions[0].Revision != 1 {
		t.Fatal("the stored history changed")
	}
}

// Build records last changed before a reused tenant was created are dropped
// from its reads; another tenant's and its own later ones stay.
func TestEarlierBuildRecordsAreDropped(t *testing.T) {
	job := func(tenant string, at int64) ImageBuildJobRecord {
		var r ImageBuildJobRecord
		r.Run.Spec.Tenant, r.Origin.At = tenant, at
		return r
	}
	context := func(tenant string, at int64) ImageBuildContextRecord {
		var r ImageBuildContextRecord
		r.Spec.Tenant, r.Origin.At = tenant, at
		return r
	}
	b := ImageBuildCatalog{
		Contexts: []ImageBuildContextRecord{context("gone", 9), context("gone", 10), context("other", 1)},
		Versions: []ImageBuildVersionRecord{{Tenant: "gone", Origin: UserOperation{At: 9}}},
		Jobs:     []ImageBuildJobRecord{job("gone", 9), job("gone", 11), job("other", 1)},
	}
	seen := withoutEarlierBuilds(b, "gone", 10)
	if len(seen.Contexts) != 2 || len(seen.Versions) != 0 || len(seen.Jobs) != 2 || seen.Jobs[0].Origin.At != 11 {
		t.Fatal(seen)
	}
	if len(b.Jobs) != 3 || b.Jobs[0].Origin.At != 9 {
		t.Fatal("the stored catalog changed")
	}
}
