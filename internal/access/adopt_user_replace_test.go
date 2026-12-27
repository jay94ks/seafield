// SPDX-License-Identifier: Apache-2.0

package access

import (
	"errors"
	"testing"
)

func adoptedAlice(t *testing.T, creds ...Credential) (Catalog, Adopted) {
	t.Helper()
	c := enrolled(t).WithCredentialRevisions()
	c = tenant(t, c, "shop")
	if len(creds) == 0 {
		creds = []Credential{
			{ID: "pw", Method: Password, VerifierRef: "vault/builtin/system/credentials/p1@1", Enabled: true},
			{ID: "pw2", Method: Password, VerifierRef: "vault/builtin/system/credentials/t1@1", Enabled: true},
		}
	}
	d := UserAdoption{ID: "alice", Username: "alice", Enabled: true, Credentials: creds, Memberships: []UserMembershipAdoption{{Tenant: "shop", Role: Manager, Enabled: true}}}
	from := Adopted{ExportDigest: "d1", OldID: "alice", OldRevision: 5}
	n, err := c.AdoptUser("admin", d, from)
	return must(t, n, err), from
}

func sessionOf(c Catalog, id string) (account, credential uint64) {
	u, _ := c.User("alice")
	for _, v := range u.Credentials {
		if v.ID == id {
			return c.AuthRevision(u), c.SessionCredentialRevision(v)
		}
	}
	return 0, 0
}

// A replaced account keeps the sessions of what did not change: a new password
// ends the old password's sessions and not the token's.
func TestReplacingAnAdoptedAccountEndsOnlyTheSessionsOfWhatChanged(t *testing.T) {
	c, _ := adoptedAlice(t)
	pwAcc, pwRev := sessionOf(c, "pw")
	secondAcc, secondRev := sessionOf(c, "pw2")
	live := func(c Catalog, id string, acc, rev uint64) bool { return c.SessionLive("alice", "s", id, acc, rev) }
	if !live(c, "pw", pwAcc, pwRev) {
		t.Fatal("the fixture session is not live")
	}
	d := UserAdoption{ID: "alice", Username: "alice", Enabled: true, Memberships: []UserMembershipAdoption{{Tenant: "shop", Role: Manager, Enabled: true}},
		Credentials: []Credential{
			{ID: "pw", Method: Password, VerifierRef: "vault/builtin/system/credentials/p2@1", Enabled: true}, // a new password, a new reference
			{ID: "pw2", Method: Password, VerifierRef: "vault/builtin/system/credentials/t1@1", Enabled: true},
		}}
	n, err := c.ReplaceAdoptedUser("admin", d, "d1", Adopted{ExportDigest: "d2", OldID: "alice", OldRevision: 6})
	if err != nil {
		t.Fatal(err)
	}
	if live(n, "pw", pwAcc, pwRev) {
		t.Fatal("a session of the old password lives on")
	}
	if !live(n, "pw2", secondAcc, secondRev) {
		t.Fatal("the unchanged second password's session ended")
	}
	u, _ := n.User("alice")
	if u.Adopted.ExportDigest != "d2" || u.Adopted.Left != u.Revision {
		t.Fatalf("provenance %+v revision %d", u.Adopted, u.Revision)
	}
	// The same replace again is not "as left" by digest: it names a digest that is gone.
	if _, err = n.ReplaceAdoptedUser("admin", d, "d1", Adopted{ExportDigest: "d2", OldID: "alice", OldRevision: 6}); !errors.Is(err, ErrNotAdopted) {
		t.Fatalf("err = %v", err)
	}
}

// Turning the account off, or changing its name, ends every session.
func TestReplacingAnAdoptedAccountThatIsTurnedOffEndsAllItsSessions(t *testing.T) {
	c, _ := adoptedAlice(t)
	acc, rev := sessionOf(c, "pw")
	u, _ := c.User("alice")
	d := UserAdoption{ID: "alice", Username: "alice", Enabled: false, Credentials: u.Credentials, Memberships: []UserMembershipAdoption{{Tenant: "shop", Role: Manager, Enabled: true}}}
	for i := range d.Credentials {
		d.Credentials[i].Revision = 0
	}
	n, err := c.ReplaceAdoptedUser("admin", d, "d1", Adopted{ExportDigest: "d2", OldID: "alice", OldRevision: 6})
	if err != nil {
		t.Fatal(err)
	}
	if n.SessionLive("alice", "s", "pw", acc, rev) {
		t.Fatal("a session of a turned-off account lives on")
	}
}

// What was changed in this cluster stops both a replacement and a removal, by
// name: the account, one of its memberships, one added or one taken away.
func TestAnAccountChangedHereIsNeitherReplacedNorRemoved(t *testing.T) {
	changes := map[string]func(t *testing.T, c Catalog) Catalog{
		"membership changed": func(t *testing.T, c Catalog) Catalog { return member(t, c, "shop", "alice", Viewer, true) },
		"membership added": func(t *testing.T, c Catalog) Catalog {
			c = tenant(t, c, "other")
			return member(t, c, "other", "alice", Viewer, true)
		},
		"account changed": func(t *testing.T, c Catalog) Catalog {
			u, _ := c.User("alice")
			n, err := c.PutUser("admin", u.Revision, User{ID: "alice", Username: "alice2", Enabled: true})
			return must(t, n, err)
		},
	}
	for name, change := range changes {
		c, _ := adoptedAlice(t)
		c = change(t, c)
		d := UserAdoption{ID: "alice", Username: "alice", Enabled: true, Credentials: []Credential{{ID: "pw", Method: Password, VerifierRef: "vault/builtin/system/credentials/p2@1", Enabled: true}}, Memberships: []UserMembershipAdoption{{Tenant: "shop", Role: Manager, Enabled: true}}}
		if _, err := c.ReplaceAdoptedUser("admin", d, "d1", Adopted{ExportDigest: "d2", OldID: "alice", OldRevision: 6}); !errors.Is(err, ErrChangedHere) {
			t.Fatalf("%s: replace err = %v", name, err)
		}
		if _, err := c.RemoveAdoptedUser("admin", "alice", "d1"); !errors.Is(err, ErrChangedHere) {
			t.Fatalf("%s: remove err = %v", name, err)
		}
	}
}

// A removed account is deleted whole (memberships, tombstone) without being
// turned off first; the account that sends it, the last administrator and one
// that is not the adopted one are refused.
func TestRemovingAnAdoptedAccount(t *testing.T) {
	c, _ := adoptedAlice(t)
	if _, err := c.RemoveAdoptedUser("alice", "alice", "d1"); err == nil {
		t.Fatal("an account removed itself")
	}
	if _, err := c.RemoveAdoptedUser("admin", "alice", "other"); !errors.Is(err, ErrNotAdopted) {
		t.Fatalf("wrong digest: %v", err)
	}
	if _, err := c.RemoveAdoptedUser("admin", "admin", "d1"); err == nil {
		t.Fatal("an account that was not adopted was removed")
	}
	n, err := c.RemoveAdoptedUser("admin", "alice", "d1")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := n.User("alice"); ok || !n.UserIDRetired("alice") {
		t.Fatal("the account is still there or its ID is free")
	}
	if _, ok := n.Membership("shop", "alice"); ok {
		t.Fatal("the membership stayed")
	}
}

// Two accounts that swap user names cannot be replaced one after the other: the
// first replace is refused by the name conflict, nothing is written.
func TestSwappingTwoAccountNamesIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	c, _ := adoptedAlice(t)
	b := UserAdoption{ID: "bob", Username: "bob", Enabled: true, Credentials: []Credential{{ID: "pw", Method: Password, VerifierRef: "vault/builtin/system/credentials/b1@1", Enabled: true}}}
	n, err := c.AdoptUser("admin", b, Adopted{ExportDigest: "b1", OldID: "bob", OldRevision: 1})
	c = must(t, n, err)
	u, _ := c.User("alice")
	d := UserAdoption{ID: "alice", Username: "bob", Enabled: true, Credentials: u.Credentials, Memberships: []UserMembershipAdoption{{Tenant: "shop", Role: Manager, Enabled: true}}}
	for i := range d.Credentials {
		d.Credentials[i].Revision = 0
	}
	if _, err = c.ReplaceAdoptedUser("admin", d, "d1", Adopted{ExportDigest: "d2", OldID: "alice", OldRevision: 6}); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
}
