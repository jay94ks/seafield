// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"errors"
	"testing"
)

func compatPassword(id string, purposes []string, tenants ...string) Credential {
	return Credential{ID: id, Method: CompatPassword, VerifierRef: "vault/builtin/compat/" + id + "@1", Enabled: true, Purposes: purposes, Tenants: tenants}
}

func setCompat(t *testing.T, c Catalog, actor, user string, v Credential) (Catalog, error) {
	t.Helper()
	return c.SetCompatPassword(actor, mustUser(t, c, user).Revision, 100, CompatPasswordChange{User: user, Credential: v})
}

// noErr takes a transition result; a panic fails the test.
func noErr(c Catalog, err error) Catalog {
	if err != nil {
		panic(err)
	}
	return c
}

func compatCatalog(t *testing.T) Catalog {
	t.Helper()
	return retireCatalog(t).WithCredentialRevisions()
}

func TestCompatPasswordSetReplaceAndPurposeRules(t *testing.T) {
	c := compatCatalog(t)
	s, issuer := revisionSession(t, c, "alice", "key")
	if _, err := retireCatalog(t).SetCompatPassword("alice", mustUser(t, c, "alice").Revision, 100, CompatPasswordChange{User: "alice", Credential: compatPassword("docker", []string{"registry"}, "first")}); err == nil {
		t.Fatal("set without credential revisions")
	}
	n, err := setCompat(t, c, "alice", "alice", compatPassword("docker", []string{"registry"}, "first"))
	c = must(t, n, err)
	if c.VerifySession(s, key(1), issuer, 100) != nil {
		t.Fatal("a compat password cut the account's session")
	}
	u := mustUser(t, c, "alice")
	if u.AuthRevision == u.Revision {
		t.Fatal("compat change moved the account revision")
	}
	if v, ok := u.CompatPassword("registry"); !ok || v.ID != "docker" || v.Revision != c.Revision() {
		t.Fatal("lookup", v)
	}
	// Replacing under the same ID moves only that credential.
	n, err = setCompat(t, c, "alice", "alice", compatPassword("docker", []string{"registry", "s3"}, "first", "second"))
	c = must(t, n, err)
	if v, _ := mustUser(t, c, "alice").CompatPassword("s3"); v.ID != "docker" || len(v.Tenants) != 2 {
		t.Fatal("replace", v)
	}
	bad := []struct {
		name  string
		actor string
		v     Credential
		want  error
	}{
		{"shared purpose", "alice", compatPassword("other", []string{"s3"}, "first"), ErrConflict},
		{"star shares every purpose", "alice", compatPassword("other", []string{"*"}, "first"), ErrConflict},
		{"another account sets it", "admin", compatPassword("other", []string{"sftp"}, "first"), ErrDenied},
		{"no scope", "alice", compatPassword("other", []string{"sftp"}), ErrInvalid},
		{"tenant not a member of", "alice", compatPassword("other", []string{"sftp"}, "third"), ErrDenied},
		{"cluster scope without a cluster role", "alice", Credential{ID: "other", Method: CompatPassword, VerifierRef: "v", Enabled: true, Purposes: []string{"sftp"}, Cluster: true}, ErrDenied},
		{"unknown purpose", "alice", compatPassword("other", []string{"ftp"}, "first"), ErrInvalid},
		{"unsorted tenants", "alice", compatPassword("other", []string{"sftp"}, "second", "first"), ErrInvalid},
		{"star with another", "alice", compatPassword("other", []string{"*", "sftp"}, "first"), ErrInvalid},
		{"already expired", "alice", func() Credential {
			v := compatPassword("other", []string{"sftp"}, "first")
			v.ExpiresAt = 100
			return v
		}(), ErrInvalid},
		{"over a key", "alice", compatPassword("key", []string{"sftp"}, "first"), ErrConflict},
		{"not compat", "alice", Credential{ID: "other", Method: Password, VerifierRef: "v", Enabled: true}, ErrInvalid},
	}
	for _, b := range bad {
		if _, err := setCompat(t, c, b.actor, "alice", b.v); !errors.Is(err, b.want) {
			t.Fatal(b.name, err)
		}
	}
	// No more than MaxCompatPasswords; each purpose once.
	v := compatPassword("sftp", []string{"sftp"}, "first")
	v.ExpiresAt, v.ReadOnly = 200, true
	c = noErr(setCompat(t, c, "alice", "alice", v))
	if _, err := setCompat(t, c, "alice", "alice", compatPassword("fourth", []string{"registry"}, "first")); err == nil {
		t.Fatal("a purpose covered twice")
	}
	// The compat password never counts as a login method.
	admin := mustUser(t, c, "admin")
	admin.Credentials = []Credential{admin.Credentials[0], {ID: "c", Method: CompatPassword, VerifierRef: "v", Enabled: true, Purposes: []string{"*"}, Cluster: true}}
	admin.Credentials[0].Enabled = false
	admin.Revision = 0
	if validUser(admin) {
		t.Fatal("an administrator with only a compat password")
	}
	// The stored form round-trips.
	raw := catalogBytes(t, c)
	d, err := Decode(raw)
	if err != nil || !bytes.Equal(catalogBytes(t, d), raw) {
		t.Fatal("decode", err)
	}
}

func TestCompatPasswordFieldsOnlyOnCompat(t *testing.T) {
	c := compatCatalog(t)
	u := mustUser(t, c, "alice")
	u.Credentials[0].Purposes = []string{"registry"}
	u.Revision = 0
	if validUser(u) {
		t.Fatal("a key with a purpose")
	}
}

func TestCompatCredentialDelete(t *testing.T) {
	c := compatCatalog(t)
	c = member(t, c, "second", "viewer", Viewer, true)
	c = noErr(setCompat(t, c, "viewer", "viewer", compatPassword("docker", []string{"registry"}, "first", "second")))
	del := func(c Catalog, actor string, d CompatCredentialDelete) (Catalog, error) {
		return c.DeleteCompatCredential(actor, mustUser(t, c, d.User).Revision, d)
	}
	// alice manages both tenants: she removes one tenant, never the whole.
	if _, err := del(c, "alice", CompatCredentialDelete{User: "viewer", Credential: "docker"}); !errors.Is(err, ErrDenied) {
		t.Fatal("manager deleted the whole credential", err)
	}
	if _, err := del(c, "alice", CompatCredentialDelete{User: "viewer", Credential: "key"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("deleted a key", err)
	}
	n := noErr(del(c, "alice", CompatCredentialDelete{User: "viewer", Credential: "docker", Tenant: "first"}))
	if v, _ := mustUser(t, n, "viewer").CompatPassword("registry"); len(v.Tenants) != 1 || v.Tenants[0] != "second" {
		t.Fatal("tenant removal", v)
	}
	n = noErr(del(n, "alice", CompatCredentialDelete{User: "viewer", Credential: "docker", Tenant: "second"}))
	if _, ok := mustUser(t, n, "viewer").CompatPassword("registry"); ok {
		t.Fatal("empty scope kept")
	}
	for _, actor := range []string{"viewer", "admin"} {
		n := noErr(del(c, actor, CompatCredentialDelete{User: "viewer", Credential: "docker"}))
		if _, ok := mustUser(t, n, "viewer").CompatPassword("registry"); ok {
			t.Fatal("delete", actor)
		}
	}
}

func retireFirst(t *testing.T, c Catalog) Catalog {
	t.Helper()
	c = beginRetire(t, c, retireTargets())
	for _, node := range []string{"old-node", "other-node"} {
		c = observeProgress(t, c, progress(c, node, 1))
	}
	return finishRetire(t, c)
}

func TestTenantRetirementLeavesCompatScopes(t *testing.T) {
	// Without compat passwords the retirement writes the bytes it always did.
	plain := compatCatalog(t)
	withCompat := noErr(setCompat(t, plain, "alice", "alice", compatPassword("both", []string{"registry"}, "first", "second")))
	withCompat = noErr(setCompat(t, withCompat, "viewer", "viewer", compatPassword("only", []string{"registry"}, "first")))
	before := mustUser(t, plain, "alice")
	plainAfter := retireFirst(t, plain)
	if a := mustUser(t, plainAfter, "alice"); a.Revision != before.Revision || !bytes.Equal(catalogBytes(t, plainAfter), catalogBytes(t, retireFirst(t, plain))) {
		t.Fatal("retirement touched an account with no compat password")
	}
	after := retireFirst(t, withCompat)
	alice := mustUser(t, after, "alice")
	if v, ok := alice.CompatPassword("registry"); !ok || len(v.Tenants) != 1 || v.Tenants[0] != "second" || v.Revision != after.Revision() || alice.Revision != after.Revision() {
		t.Fatal("alice scope", v)
	}
	if alice.AuthRevision == alice.Revision {
		t.Fatal("follow-delete moved the account revision")
	}
	if _, ok := mustUser(t, after, "viewer").CompatPassword("registry"); ok {
		t.Fatal("a scope left empty was kept")
	}
	raw := catalogBytes(t, after)
	if d, err := Decode(raw); err != nil || !bytes.Equal(catalogBytes(t, d), raw) {
		t.Fatal("decode", err)
	}
}
