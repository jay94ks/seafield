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
	a := tenantAdoption(t, "shop", []string{"node-a"}, 7)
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
	refused("another export", tenantAdoption(t, "shop", []string{"node-a"}, 8), "already exists")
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
