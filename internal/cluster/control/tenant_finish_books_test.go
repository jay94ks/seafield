// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/images"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/netpolicy"
)

// A tenant that holds rows in a book the finish clears: the finish needs
// AppTenantFinishBooksV1, and the same request after a refusal then finishes.
func TestTenantFinishClearsTheBooksRows(t *testing.T) {
	domain := func(f *backupCoreFixture) {
		value, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "gone"}})
		f.apply("domain", IngressTreeChangeAction, 0, IngressTreeChange{Scope: "-", Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "gone.example.com", Value: value}}}, state.Applied)
	}
	egress := func(f *backupCoreFixture) {
		f.apply("egress", EgressAction, 0, EgressChange{Scope: netpolicy.Scope{Tenant: "gone"}, Change: netpolicy.Change{Deny: &netpolicy.ListDelta{Add: []string{"*.ads.example"}}}}, state.Applied)
	}
	sources := func(f *backupCoreFixture) {
		f.apply("mirror", "put-external-registry", 0, ExternalRegistryPut{images.Source{ID: "mirror", Authority: "ghcr.io", Repository: "**", Enabled: true, Auth: "none"}}, state.Applied)
		f.apply("sources", TenantRegistrySourcesAction, 0, TenantRegistrySourcesChange{Tenant: "gone", Disable: []string{"external/mirror"}}, state.Applied)
	}
	for name, rows := range map[string][]func(*backupCoreFixture){
		"egress": {egress}, "registry sources": {sources}, "ingress tree": {domain},
		"all": {egress, sources, domain},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBackupCore(t)
			f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageVolumes, access.ManageCluster, access.ManageNetwork, access.ManageRegistry, access.ManageRoutes, access.ManageMembers}}}
			f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
			f.apply("make", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
			for _, add := range rows {
				add(f)
			}
			row := func() access.Tenant {
				c, _ := f.p.Catalog(f.s)
				v, _ := c.Tenant("gone")
				return v
			}
			q := TenantRetirementSelection{Tenant: "gone", Operation: "delete"}
			f.apply("begin", "begin-tenant-retirement", row().Revision, q, state.Applied)
			reportGone(t, f)
			f.apply("finish-before", "finish-tenant-retirement", row().Revision, q, state.Invalid)
			if row().Phase != access.TenantRetiring {
				t.Fatal(row().Phase)
			}
			f.finishBooks = true
			f.apply("finish", "finish-tenant-retirement", row().Revision, q, state.Applied)
			f.finishBooks = false
			if row().Phase != access.TenantDeleted {
				t.Fatal(row().Phase)
			}
			encoded, err := state.Encode(f.s)
			if err != nil {
				t.Fatal(err)
			}
			if f.s, err = state.Decode(encoded); err != nil {
				t.Fatal(err)
			}
			if err := f.p.validateTenantRetirements(f.s); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// DNS upstream records keep a deleted tenant's row (their TenantGone drops
// only a tenant the catalog no longer holds), so they never stop a finish.
func TestTenantFinishKeepsDNSUpstreams(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("make", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	f.apply("dns", DNSUpstreamsAction, 0, DNSUpstreamsChange{Tenant: "gone", Change: netpolicy.Change{Allow: &netpolicy.ListDelta{Add: []string{"1.1.1.1"}}}}, state.Applied)
	c, _ := f.p.Catalog(f.s)
	v, _ := c.Tenant("gone")
	q := TenantRetirementSelection{Tenant: "gone", Operation: "delete"}
	f.apply("begin", "begin-tenant-retirement", v.Revision, q, state.Applied)
	reportGone(t, f)
	c, _ = f.p.Catalog(f.s)
	v, _ = c.Tenant("gone")
	f.apply("finish", "finish-tenant-retirement", v.Revision, q, state.Applied)
}

// Only the keys the finish writes are admitted: a book that holds another
// tenant's rows and none of the finishing one is not.
func TestTenantFinishAdmitsOnlyItsOwnBooks(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("make", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	f.apply("other", EgressAction, 0, EgressChange{Scope: netpolicy.Scope{Tenant: "tenant"}, Change: netpolicy.Change{Deny: &netpolicy.ListDelta{Add: []string{"*.ads.example"}}}}, state.Applied)
	c, _ := f.p.Catalog(f.s)
	v, _ := c.Tenant("gone")
	q := TenantRetirementSelection{Tenant: "gone", Operation: "delete"}
	f.apply("begin", "begin-tenant-retirement", v.Revision, q, state.Applied)
	reportGone(t, f)
	c, _ = f.p.Catalog(f.s)
	v, _ = c.Tenant("gone")
	raw, err := ChangeBytes("finish-tenant-retirement", "admin", v.Revision, q)
	if err != nil {
		t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: "finish", RootRevision: f.s.Object(CatalogKey).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	finishBooks, _ := buildinfo.NewFeatures(buildinfo.AppTenantFinishBooksV1)
	cmd, err := op.SignedCommand()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Features, _ = f.p.CommandFeatures(op, f.s, finishBooks)
	if f.p.AdmitAppPatch(f.s, cmd, []string{EgressKey}) {
		t.Fatal("another tenant's book was admitted")
	}
}

// reportGone is node-a's signed closure of the retiring tenant "gone".
func reportGone(t *testing.T, f *backupCoreFixture) {
	t.Helper()
	c, _ := f.p.Catalog(f.s)
	v, _ := c.Tenant("gone")
	original := v.Retirement
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	proof := access.TenantReport{Cluster: f.p.Cluster, Tenant: "gone", Operation: original.Operation, Node: "node-a", Owner: owner, StartedRevision: original.StartedRevision, InventoryHash: original.InventoryHash, OwnersHash: original.OwnersHash, Sequence: 1, Quiesced: true}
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
}

// Once a deletion began, egress rules and registry sources take no change, and
// an ingress domain does: a finish refused for domains alone has a way out by
// hand, one refused for the other two does not.
func TestTenantRowsRemovedByHandAfterBegin(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster, access.ManageNetwork, access.ManageRegistry, access.ManageRoutes}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("make", "create-tenant", 0, TenantID{ID: "gone"}, state.Applied)
	value, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "gone"}})
	f.apply("domain", IngressTreeChangeAction, 0, IngressTreeChange{Scope: "-", Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "gone.example.com", Value: value}}}, state.Applied)
	rules := netpolicy.Change{Deny: &netpolicy.ListDelta{Add: []string{"*.ads.example"}}}
	f.apply("egress", EgressAction, 0, EgressChange{Scope: netpolicy.Scope{Tenant: "gone"}, Change: rules}, state.Applied)
	c, _ := f.p.Catalog(f.s)
	v, _ := c.Tenant("gone")
	q := TenantRetirementSelection{Tenant: "gone", Operation: "delete"}
	f.apply("begin", "begin-tenant-retirement", v.Revision, q, state.Applied)
	reportGone(t, f)
	f.apply("egress-off", EgressAction, 1, EgressChange{Scope: netpolicy.Scope{Tenant: "gone"}, Change: netpolicy.Change{Deny: &netpolicy.ListDelta{Remove: []string{"*.ads.example"}}}}, state.Forbidden)
	book, err := f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("domain-off", IngressTreeChangeAction, book.Roots["-"], IngressTreeChange{Scope: "-", Ops: []tree.Op{{Op: tree.OpDomainRemove, Address: "gone.example.com"}}}, state.Applied)
}
