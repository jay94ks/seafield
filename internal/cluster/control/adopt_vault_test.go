// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/secrets"
)

func vaultAdoption(t *testing.T, kind string, d VaultAdoption, rev uint64) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: kind, OldID: d.Realm + "/" + d.ID, OldRevision: rev, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

// adopt-group and adopt-secret register a realm's root, a group and secrets
// under their old IDs whatever the order they arrive in, keep the old order of
// the group's children, and answer the same item again, a missing parent, a
// taken ID and a changed item each with its own closed code. A secret is
// listed as adopted only when its value exists, which this step does not write.
func TestAdoptVaultGroupsAndSecrets(t *testing.T) {
	f := newNodeStorageFixture(t)
	root := vaultAdoption(t, "group", VaultAdoption{Realm: "", ID: "root", Kind: "group"}, 3)
	shop := vaultAdoption(t, "group", VaultAdoption{Realm: "", ID: "shop", Parent: "root", Kind: "group", Order: []string{"db", "mail"}}, 5)
	db := vaultAdoption(t, "secrets", VaultAdoption{Realm: "", ID: "db", Parent: "shop", Kind: "secret", Keys: []string{"PASSWORD", "USER"}}, 7)
	mail := vaultAdoption(t, "secrets", VaultAdoption{Realm: "", ID: "mail", Parent: "shop", Kind: "secret", Keys: []string{"TOKEN"}}, 2)

	// A child before its parent, and before the realm has a tree: refused with
	// the check code, nothing written.
	if _, r := f.try("admin", AdoptSecretAction, 0, db); r.Code != state.NotMet || !strings.Contains(r.Reason, "no vault tree") {
		t.Fatalf("a secret before its realm: %v %q", r.Code, r.Reason)
	}
	f.apply("admin", AdoptGroupAction, 0, root, state.Applied)
	if _, r := f.try("admin", AdoptSecretAction, 0, db); r.Code != state.NotMet || !strings.Contains(r.Reason, "not adopted yet") {
		t.Fatalf("a secret before its parent: %v %q", r.Code, r.Reason)
	}
	f.apply("admin", AdoptGroupAction, 0, shop, state.Applied)
	f.apply("admin", AdoptSecretAction, 0, mail, state.Applied) // the old order says db first
	f.apply("admin", AdoptSecretAction, 0, db, state.Applied)

	v, err := f.p.Vault(f.s)
	if err != nil {
		t.Fatal(err)
	}
	tree := v.Trees[""]
	if o, _ := tree.Object("shop"); !slices.Equal(o.Entries, []string{"db", "mail"}) || o.Adopted == nil || o.Adopted.OldRevision != 5 {
		t.Fatalf("the group: %+v", o)
	}
	if o, _ := tree.Object("db"); o.Status != secrets.ReferencePending || !slices.Equal(o.Reference.Keys, []string{"PASSWORD", "USER"}) || o.Adopted.OldID != "/db" {
		t.Fatalf("the secret: %+v", o)
	}
	got, err := f.p.Adopted(f.s, "group")
	if err != nil || len(got) != 2 || got["/shop"] != (AdoptedItem{Digest: shop.Digest, NewID: "/shop"}) {
		t.Fatalf("adopted groups: %v %v", got, err)
	}
	if secretsAdopted, _ := f.p.Adopted(f.s, "secrets"); len(secretsAdopted) != 0 {
		t.Fatal("secrets with no value listed as adopted", secretsAdopted)
	}

	// The same item again writes nothing; another item for a taken ID,
	// a digest that is not the item's and data that is not the item's are refused.
	revision := f.s.Object(VaultKey).Revision
	if _, r := f.try("admin", AdoptSecretAction, 0, db); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same item: %v %q", r.Code, r.Reason)
	}
	other := vaultAdoption(t, "secrets", VaultAdoption{Realm: "", ID: "db", Parent: "shop", Kind: "secret", Keys: []string{"OTHER"}}, 8)
	if _, r := f.try("admin", AdoptSecretAction, 0, other); r.Code != state.NotMet || !strings.Contains(r.Reason, "already exists") {
		t.Fatalf("another item for a taken ID: %v %q", r.Code, r.Reason)
	}
	// The command of a secret carries no boxes (they are sealed values and stay
	// out of the Raft log) and is recorded under the digest as sent.
	boxed := vaultAdoption(t, "secrets", VaultAdoption{Realm: "", ID: "boxed", Parent: "shop", Kind: "secret", Keys: []string{"K"}}, 2)
	boxed.Boxes = []exportbundle.Box{{Voter: [32]byte{1}, Sealed: []byte("sealed")}}
	if _, r := f.try("admin", AdoptSecretAction, 0, boxed); r.Code != state.NotMet || !strings.Contains(r.Reason, "must not carry the sealed boxes") {
		t.Fatalf("a secret command with boxes: %v %q", r.Code, r.Reason)
	}
	short := vaultAdoption(t, "secrets", VaultAdoption{Realm: "", ID: "short", Parent: "shop", Kind: "secret", Keys: []string{"K"}}, 3)
	short.Digest = "00"
	if _, r := f.try("admin", AdoptSecretAction, 0, short); r.Code != state.NotMet || !strings.Contains(r.Reason, "digest") {
		t.Fatalf("a secret with no digest: %v %q", r.Code, r.Reason)
	}
	liar := vaultAdoption(t, "secrets", VaultAdoption{Realm: "", ID: "mail", Parent: "shop", Kind: "secret", Keys: []string{"TOKEN"}}, 2)
	liar.OldID = "/other"
	liar.Digest = exportbundle.AdoptionDigest(liar)
	if _, r := f.try("admin", AdoptSecretAction, 0, liar); r.Code != state.NotMet {
		t.Fatalf("data that is not the item's: %v", r.Code)
	}
	stray := vaultAdoption(t, "secrets", VaultAdoption{Realm: "", ID: "stray", Parent: "shop", Kind: "secret", Keys: []string{"K"}}, 1)
	if _, r := f.try("admin", AdoptSecretAction, 0, stray); r.Code != state.NotMet || !strings.Contains(r.Reason, "old order") {
		t.Fatalf("a child outside the old order: %v %q", r.Code, r.Reason)
	}
	// A narrower actor and a wrong kind for the action change nothing.
	if _, r := f.try("manager", AdoptGroupAction, 0, vaultAdoption(t, "group", VaultAdoption{Realm: "", ID: "g2", Parent: "root", Kind: "group"}, 1)); r.Code == state.Applied {
		t.Fatal("a workspace manager adopted into the cluster realm")
	}
	if _, r := f.try("admin", AdoptGroupAction, 0, db); r.Code != state.NotMet {
		t.Fatalf("a secret item under adopt-group: %v", r.Code)
	}
	if f.s.Object(VaultKey).Revision != revision {
		t.Fatal("a refused adoption changed the vault")
	}
}

// The second import replaces an adopted group with the later export's item and
// takes away what the later export no longer carries: a secret first, then its
// emptied group. The same item again, an item that does not replace what is
// recorded, and a group that still holds a secret each answer with their own
// reason; nothing is written by a refusal.
func TestAdoptVaultReplacesAndRemoves(t *testing.T) {
	f := newNodeStorageFixture(t)
	root := vaultAdoption(t, "group", VaultAdoption{Realm: "", ID: "root", Kind: "group"}, 3)
	shop := vaultAdoption(t, "group", VaultAdoption{Realm: "", ID: "shop", Parent: "root", Kind: "group", Order: []string{"db"}}, 5)
	db := vaultAdoption(t, "secrets", VaultAdoption{Realm: "", ID: "db", Parent: "shop", Kind: "secret", Keys: []string{"USER"}}, 7)
	f.apply("admin", AdoptGroupAction, 0, root, state.Applied)
	f.apply("admin", AdoptGroupAction, 0, shop, state.Applied)
	f.apply("admin", AdoptSecretAction, 0, db, state.Applied)

	later := vaultAdoption(t, "group", VaultAdoption{Realm: "", ID: "shop", Parent: "root", Kind: "group", ACL: secrets.ACL{Users: []string{"admin"}}, Order: []string{"db"}}, 9)
	later.Replaces = shop.Digest
	f.apply("admin", AdoptGroupAction, 0, later, state.Applied)
	v, err := f.p.Vault(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if o, _ := v.Trees[""].Object("shop"); o.Adopted.ExportDigest != later.Digest || o.Adopted.OldRevision != 9 || !slices.Equal(o.ACL.Users, []string{"admin"}) {
		t.Fatalf("the replaced group: %+v", o)
	}
	if _, r := f.try("admin", AdoptGroupAction, 0, later); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same replacement again: %v %q", r.Code, r.Reason)
	}
	wrong := later
	wrong.Replaces = strings.Repeat("0", 64)
	wrong.OldRevision = 10
	wrong.Digest = exportbundle.AdoptionDigest(wrong)
	if _, r := f.try("admin", AdoptGroupAction, 0, wrong); r.Code != state.NotMet || !strings.Contains(r.Reason, "does not replace") {
		t.Fatalf("an item that replaces another adoption: %v %q", r.Code, r.Reason)
	}

	gone := func(kind string, of exportbundle.Adoption) exportbundle.Adoption {
		a := exportbundle.Adoption{Kind: kind, OldID: of.OldID, BundleID: "bundle-2", Replaces: of.Digest}
		a.Digest = exportbundle.AdoptionDigest(a)
		return a
	}
	revision := f.s.Object(VaultKey).Revision
	if _, r := f.try("admin", AdoptGroupAction, 0, gone("group", later)); r.Code != state.NotMet || !strings.Contains(r.Reason, "not taken away") {
		t.Fatalf("a group that still holds a secret: %v %q", r.Code, r.Reason)
	}
	if _, r := f.try("admin", AdoptSecretAction, 0, gone("secrets", shop)); r.Code != state.NotMet {
		t.Fatalf("a secret removal that names a group's adoption: %v", r.Code)
	}
	if f.s.Object(VaultKey).Revision != revision {
		t.Fatal("a refusal changed the vault")
	}
	f.apply("admin", AdoptSecretAction, 0, gone("secrets", db), state.Applied)
	f.apply("admin", AdoptGroupAction, 0, gone("group", later), state.Applied)
	if _, r := f.try("admin", AdoptSecretAction, 0, gone("secrets", db)); r.Code != state.NotMet || !strings.Contains(r.Reason, "none is recorded") {
		t.Fatalf("a removal again: %v %q", r.Code, r.Reason)
	}
}
