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
	f.apply("admin", AdoptTenantAction, 0, tenantAdoption(t, "shop", []string{"node-a"}, 1), state.Applied)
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
	if _, r := f.try("admin", AdoptUserAction, 0, userAdoption(t, clash, 1)); r.Code != state.NotMet || !strings.Contains(r.Reason, "user name alice") {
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
