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

func userAdoption(t *testing.T, d access.UserAdoption, rev uint64) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "users", OldID: d.ID, OldRevision: rev, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

// adopt-user registers an account with its credentials whole (public records,
// verifier references) and its memberships, counts its own revisions, records
// where it came from, and refuses by name: a tenant that is not adopted yet, a
// user name another account uses, another account with the ID.
func TestAdoptUser(t *testing.T) {
	f := newNodeStorageFixture(t)
	adoptNodeA(t, f)
	f.apply("admin", AdoptTenantAction, 0, tenantAdoption(t, "shop", []string{oldNodeA}, 1), state.Applied)
	key := [32]byte{7}
	d := access.UserAdoption{
		ID: "alice", Username: "alice", Enabled: true,
		Credentials: []access.Credential{
			{ID: "key", Method: access.PrivateKey, PublicKey: key, Enabled: true, Label: "laptop", Revision: 0},
			{ID: "pw", Method: access.Password, VerifierRef: "vault/builtin/system/credentials/x@1", Enabled: true},
		},
		Memberships: []access.UserMembershipAdoption{{Tenant: "shop", Role: access.Manager, Enabled: true}},
	}
	a := userAdoption(t, d, 5)

	// A tenant that is not here refuses only this item, by name.
	bad := d
	bad.ID, bad.Username = "bob", "bob"
	bad.Memberships = []access.UserMembershipAdoption{{Tenant: "ghost", Role: access.Viewer, Enabled: true}}
	if _, r := f.try("admin", AdoptUserAction, 0, userAdoption(t, bad, 1)); r.Code != state.NotMet || !strings.Contains(r.Reason, "tenant ghost") {
		t.Fatalf("missing tenant: %v %q", r.Code, r.Reason)
	}

	f.apply("admin", AdoptUserAction, 0, a, state.Applied)
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	u, ok := c.User("alice")
	if !ok || !u.Enabled || len(u.Credentials) != 2 || u.Adopted == nil || u.Adopted.ExportDigest != a.Digest || u.Adopted.OldRevision != 5 {
		t.Fatalf("adopted account: %+v", u)
	}
	if u.Credentials[1].VerifierRef != "vault/builtin/system/credentials/x@1" || u.Credentials[0].PublicKey != key || u.Credentials[0].Label != "laptop" {
		t.Fatalf("credentials were not carried whole: %+v", u.Credentials)
	}
	if err := c.Authorize("alice", "shop", access.Deploy, ""); err != nil {
		t.Fatalf("the membership was not carried: %v", err)
	}
	got, err := f.p.Adopted(f.s, "users")
	if err != nil || len(got) != 1 || got["alice"] != (AdoptedItem{Digest: a.Digest, NewID: "alice"}) {
		t.Fatalf("adopted users: %v %v", got, err)
	}

	revision := f.s.Object(CatalogKey).Revision
	if _, r := f.try("admin", AdoptUserAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", r.Code, r.Reason)
	}
	if f.s.Object(CatalogKey).Revision != revision {
		t.Fatal("an adoption of the same digest changed the catalog")
	}
	// Another account with that user name, and another content under the ID.
	clash := d
	clash.ID = "alice2"
	if _, r := f.try("admin", AdoptUserAction, 0, userAdoption(t, clash, 1)); r.Code != state.NotMet || !strings.Contains(r.Reason, "user name alice") || !strings.Contains(r.Reason, "another user name") {
		t.Fatalf("name clash: %v %q", r.Code, r.Reason)
	}
	other := d
	other.Enabled = false
	if _, r := f.try("admin", AdoptUserAction, 0, userAdoption(t, other, 6)); r.Code != state.NotMet || !strings.Contains(r.Reason, "already exists") {
		t.Fatalf("other content under the ID: %v %q", r.Code, r.Reason)
	}
	if _, r := f.try("manager", AdoptUserAction, 0, userAdoption(t, bad, 1)); r.Code == state.Applied {
		t.Fatal("a non-admin adopted an account")
	}
}

// A later export replaces an adopted account under the digest the catalog
// recorded, refuses one that names another digest, an older export, or an
// account changed here, and takes back an account that is gone; the sender's own
// account is never removed. The same replacement again changes nothing.
func TestAdoptUserReplaceAndRemove(t *testing.T) {
	f := newNodeStorageFixture(t)
	adoptNodeA(t, f)
	f.apply("admin", AdoptTenantAction, 0, tenantAdoption(t, "shop", []string{oldNodeA}, 1), state.Applied)
	d := access.UserAdoption{ID: "alice", Username: "alice", Enabled: true,
		Credentials: []access.Credential{{ID: "pw", Method: access.Password, VerifierRef: "vault/builtin/system/credentials/p1@1", Enabled: true}}}
	a := userAdoption(t, d, 5)
	f.apply("admin", AdoptUserAction, 0, a, state.Applied)

	changed := d
	changed.Credentials = []access.Credential{{ID: "pw", Method: access.Password, VerifierRef: "vault/builtin/system/credentials/p2@1", Enabled: true}}
	r := userAdoption(t, changed, 6)
	// Without the digest it replaces, an adopted account stays refused.
	if _, res := f.try("admin", AdoptUserAction, 0, r); res.Code != state.NotMet || !strings.Contains(res.Reason, "already exists") {
		t.Fatalf("no Replaces: %v %q", res.Code, res.Reason)
	}
	wrong := r
	wrong.Replaces = "not-the-digest"
	if _, res := f.try("admin", AdoptUserAction, 0, wrong); res.Code != state.NotMet || !strings.Contains(res.Reason, "does not replace the adoption recorded") {
		t.Fatalf("wrong digest: %v %q", res.Code, res.Reason)
	}
	older := userAdoption(t, changed, 4)
	older.Replaces = a.Digest
	if _, res := f.try("admin", AdoptUserAction, 0, older); res.Code != state.NotMet || !strings.Contains(res.Reason, "older") {
		t.Fatalf("older export: %v %q", res.Code, res.Reason)
	}
	r.Replaces = a.Digest
	f.apply("admin", AdoptUserAction, 0, r, state.Applied)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("alice")
	if u.Credentials[0].VerifierRef != "vault/builtin/system/credentials/p2@1" || u.Adopted.ExportDigest != r.Digest || u.Adopted.OldRevision != 6 {
		t.Fatalf("replaced account: %+v", u)
	}
	revision := f.s.Object(CatalogKey).Revision
	if _, res := f.try("admin", AdoptUserAction, 0, r); res.Code != state.NotMet || !strings.Contains(res.Reason, "already adopted") || f.s.Object(CatalogKey).Revision != revision {
		t.Fatalf("the same replacement again: %v %q", res.Code, res.Reason)
	}
	got, _ := f.p.Adopted(f.s, "users")
	if got["alice"].Digest != r.Digest {
		t.Fatalf("adopted: %v", got)
	}

	// An account changed in this cluster is neither replaced nor removed.
	cur, _ := c.User("alice")
	f.apply("admin", "put-user", cur.Revision, access.User{ID: "alice", Username: "alice2", Enabled: true}, state.Applied)
	again := userAdoption(t, d, 7)
	again.Replaces = r.Digest
	if _, res := f.try("admin", AdoptUserAction, 0, again); res.Code != state.NotMet || !strings.Contains(res.Reason, "changed in this cluster") {
		t.Fatalf("changed here: %v %q", res.Code, res.Reason)
	}
	gone := exportbundle.Adoption{Kind: "users", OldID: "alice", BundleID: "bundle-2", Replaces: r.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	if _, res := f.try("admin", AdoptUserAction, 0, gone); res.Code != state.NotMet || !strings.Contains(res.Reason, "changed in this cluster") {
		t.Fatalf("removal of a changed account: %v %q", res.Code, res.Reason)
	}
}

// A removal takes the account, its memberships and leaves its ID retired; the
// account that sends the request is not removed by it.
func TestAdoptUserRemoval(t *testing.T) {
	f := newNodeStorageFixture(t)
	d := access.UserAdoption{ID: "carol", Username: "carol", Enabled: true,
		Credentials: []access.Credential{{ID: "pw", Method: access.Password, VerifierRef: "vault/builtin/system/credentials/c1@1", Enabled: true}}}
	a := userAdoption(t, d, 5)
	f.apply("admin", AdoptUserAction, 0, a, state.Applied)
	gone := exportbundle.Adoption{Kind: "users", OldID: "carol", BundleID: "bundle-2", Replaces: a.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	f.apply("admin", AdoptUserAction, 0, gone, state.Applied)
	c, _ := f.p.Catalog(f.s)
	if _, ok := c.User("carol"); ok || !c.UserIDRetired("carol") {
		t.Fatal("the account is still there, or its ID is free")
	}
	// The sender's own account is not removed by an import it runs.
	own := exportbundle.Adoption{Kind: "users", OldID: "admin", BundleID: "bundle-2", Replaces: "d"}
	own.Digest = exportbundle.AdoptionDigest(own)
	if _, res := f.try("admin", AdoptUserAction, 0, own); res.Code != state.NotMet || !strings.Contains(res.Reason, "runs this import") {
		t.Fatalf("own account: %v %q", res.Code, res.Reason)
	}
}
