// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// oldNodeA is the id the old cluster knew node-a by: the ids in a bundle are
// always the old ones.
const (
	oldNodeA = "00000000000000a1"
	oldNodeB = "00000000000000b1"
)

// oldNodeAdoption is the adoption of the node name, which the old cluster knew
// by the id old.
func oldNodeAdoption(t *testing.T, name, old string) exportbundle.Adoption {
	t.Helper()
	owner := strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64)
	return nodeAdoption(t, NodeAdoptionData{Name: name, OldOwners: []string{owner}, OldNodeID: old}, 3)
}

// adoptNodeA registers node-a from an export that knew it as oldNodeA.
func adoptNodeA(t *testing.T, f *nodeStorageFixture) {
	t.Helper()
	f.apply("admin", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
}

func tenantAdoption(t *testing.T, id string, nodes []string, rev uint64) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(access.TenantAdoption{ID: id, AllowedNodes: nodes, ImageSources: []access.TrustRule{{Registry: "docker.io", Repository: "**"}}})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "tenants", OldID: id, OldRevision: rev, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

// adopt-tenant registers a tenant from an export with its provenance, applies
// again for the same export without changing anything, and never takes over a
// tenant that exists otherwise. Every refusal is a closed code and names no
// value.
func TestAdoptTenant(t *testing.T) {
	f := newNodeStorageFixture(t)
	a := tenantAdoption(t, "shop", []string{oldNodeA}, 7)
	if _, r := f.try("admin", AdoptTenantAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "the old node "+oldNodeA+", which was not re-registered") || !strings.Contains(r.Reason, "shop") {
		t.Fatalf("a tenant naming an old node that was not re-registered: code %v reason %q", r.Code, r.Reason)
	}
	adoptNodeA(t, f)
	f.apply("admin", AdoptTenantAction, 0, a, state.Applied)
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	tenant, ok := c.Tenant("shop")
	if !ok || tenant.Phase != access.TenantActive || !tenant.Enabled || len(tenant.AllowedNodes) != 1 || tenant.AllowedNodes[0] != "node-a" {
		t.Fatalf("adopted tenant: %+v", tenant)
	}
	if tenant.Adopted == nil || tenant.Adopted.ExportDigest != a.Digest || tenant.Adopted.OldID != "shop" || tenant.Adopted.OldRevision != 7 {
		t.Fatalf("provenance: %+v", tenant.Adopted)
	}

	got, err := f.p.Adopted(f.s, "tenants")
	if err != nil || len(got) != 1 || got["shop"] != (AdoptedItem{Digest: a.Digest, NewID: "shop"}) {
		t.Fatalf("adopted tenants: %v %v", got, err)
	}
	if other, _ := f.p.Adopted(f.s, "secrets"); len(other) != 0 {
		t.Fatal("a kind that is not adopted yet lists items")
	}
	// The same export again changes nothing: a typed "already adopted" refusal.
	revision := f.s.Object(CatalogKey).Revision
	if _, r := f.try("admin", AdoptTenantAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same export again: code %v reason %q", r.Code, r.Reason)
	}
	if got := f.s.Object(CatalogKey).Revision; got != revision {
		t.Fatalf("an adoption of the same digest changed the catalog: %d -> %d", revision, got)
	}

	refused := func(name string, a exportbundle.Adoption, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptTenantAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: code %v reason %q, want a refusal with %q", name, r.Code, r.Reason, want)
		}
	}
	// Another export of the same tenant, and a tenant created here.
	refused("another export", tenantAdoption(t, "shop", []string{oldNodeA}, 8), "already exists")
	f.apply("admin", "create-tenant", 0, TenantID{ID: "made"}, state.Applied)
	refused("created here", tenantAdoption(t, "made", nil, 1), "already exists")
	// A node that is not in the new cluster refuses only this item.
	refused("unknown node", tenantAdoption(t, "far", []string{"no-such-node"}, 1), "no-such-node")
	if c, _ = f.p.Catalog(f.s); func() bool { _, ok := c.Tenant("far"); return ok }() {
		t.Fatal("a refused adoption left a tenant")
	}
	// A client digest that is not the item's, a wrong kind and data for another id.
	bad := tenantAdoption(t, "dig", nil, 1)
	bad.Digest = strings.Repeat("0", 64)
	refused("digest", bad, "digest")
	kind := tenantAdoption(t, "kind", nil, 1)
	kind.Kind = "secrets"
	kind.Digest = exportbundle.AdoptionDigest(kind)
	refused("kind", kind, "kind")
	other := tenantAdoption(t, "ident", nil, 1)
	other.OldID = "someone-else"
	other.Digest = exportbundle.AdoptionDigest(other)
	refused("old id", other, "data")
	// Only a system administrator adopts.
	_, r := f.try("manager", AdoptTenantAction, 0, tenantAdoption(t, "m", nil, 1))
	if r.Code == state.Applied {
		t.Fatal("a tenant manager adopted a tenant")
	}
}

// A later export gives an adopted tenant its servers and image sources again,
// while the tenant is as the adoption left it; one changed here, adopted from
// another export, or no longer carried is refused by name and stays.
func TestAdoptTenantReplaceAndRemoval(t *testing.T) {
	f := newNodeStorageFixture(t)
	adoptNodeA(t, f)
	first := tenantAdoption(t, "shop", []string{oldNodeA}, 7)
	f.apply("admin", AdoptTenantAction, 0, first, state.Applied)
	later := func(nodes []string, rev uint64, replaces string) exportbundle.Adoption {
		a := tenantAdoption(t, "shop", nodes, rev)
		a.Replaces = replaces
		a.Digest = exportbundle.AdoptionDigest(a)
		return a
	}
	refused := func(a exportbundle.Adoption, want string) {
		t.Helper()
		if _, r := f.try("admin", AdoptTenantAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("code %v reason %q (want %q)", r.Code, r.Reason, want)
		}
	}
	tenant := func() access.Tenant {
		c, err := f.p.Catalog(f.s)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := c.Tenant("shop")
		return v
	}
	refused(later([]string{oldNodeA}, 9, strings.Repeat("a", 64)), "does not replace")
	refused(later([]string{"no-such-node"}, 9, first.Digest), "no-such-node")
	gone := exportbundle.Adoption{Kind: "tenants", OldID: "shop", OldRevision: 9, BundleID: "bundle-1", Replaces: first.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	refused(gone, "does not remove a tenant")

	second := later(nil, 9, first.Digest)
	f.apply("admin", AdoptTenantAction, 0, second, state.Applied)
	if v := tenant(); len(v.AllowedNodes) != 0 || v.Adopted == nil || v.Adopted.ExportDigest != second.Digest || v.Adopted.OldRevision != 9 || v.Adopted.Left != v.Revision {
		t.Fatalf("after the replacement: %+v %+v", v, v.Adopted)
	}
	refused(second, "already adopted")
	// A person changes the tenant here: the next export does not overwrite it.
	f.apply("admin", "set-nodes", tenant().Revision, NodeChange{Tenant: "shop", Add: []string{"node-a"}}, state.Applied)
	refused(later([]string{oldNodeA}, 11, second.Digest), "changed in this cluster")
	if v := tenant(); len(v.AllowedNodes) != 1 {
		t.Fatalf("a refused item changed the tenant: %+v", v)
	}
}

// A bundle names nodes by the old cluster's ids (a tenant's servers) or by
// name (a root); the new cluster keeps the id of the node adopted for them,
// which is another one. Run again, the same bundle is "already adopted", not a
// change, and an old id nothing was re-registered for stops by kind, name and
// id.
func TestAdoptKeepsTheNewNodeIDNotTheOldOne(t *testing.T) {
	const newID = "00000000000000c1"
	f := newNodeStorageFixtureOn(t, newID)
	adoptNodeA(t, f)

	tenant := tenantAdoption(t, "shop", []string{oldNodeA}, 7)
	f.apply("admin", AdoptTenantAction, 0, tenant, state.Applied)
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := c.Tenant("shop"); len(v.AllowedNodes) != 1 || v.AllowedNodes[0] != newID {
		t.Fatalf("the tenant keeps %v, want [%s]", v.AllowedNodes, newID)
	}
	if _, r := f.try("admin", AdoptTenantAction, 0, tenant); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same bundle again: %v %q", r.Code, r.Reason)
	}

	root := StorageAdoption{Node: "node-a", ID: "data", Path: "/srv/sfc-data", Tenants: []string{"shop"}, CapacityBytes: 1 << 30}
	data, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "storage", OldID: "node-a/data", OldRevision: 2, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	f.apply("admin", AdoptStorageAction, 0, a, state.Applied)
	roots, err := f.p.NodeStorage(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := roots.Root(newID, "data"); !ok {
		t.Fatal("the root is not kept under the new node id")
	}
	if _, ok := roots.Root("node-a", "data"); ok {
		t.Fatal("the root is kept under the node's name")
	}

	stray := tenantAdoption(t, "lost", []string{"00000000000000f9"}, 1)
	if _, r := f.try("admin", AdoptTenantAction, 0, stray); r.Code != state.NotMet || !strings.Contains(r.Reason, "tenant lost names the old node 00000000000000f9, which was not re-registered") {
		t.Fatalf("an old node nothing was re-registered for: %v %q", r.Code, r.Reason)
	}
}
