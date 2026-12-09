// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"crypto/ed25519"
	"testing"
)

// revisionSession is signedSession with the revisions an issuer puts in now.
func revisionSession(t *testing.T, c Catalog, user, credential string) (Session, Issuer) {
	t.Helper()
	s, issuer, _ := signedSession(c, user, credential, []Scope{{Tenant: "*", Actions: []Action{Read}}})
	u, _ := c.User(user)
	s.AccountRevision = c.AuthRevision(u)
	for _, v := range u.Credentials {
		if v.ID == credential {
			s.CredentialRevision = c.SessionCredentialRevision(v)
		}
	}
	return resign(s), issuer
}

func twoKeyUser() User {
	u := user("alice", false)
	u.Credentials = append(u.Credentials, Credential{ID: "second", Method: PrivateKey, PublicKey: key(77), Enabled: true})
	return u
}

func TestCredentialRevisionsOffKeepsTheStoredFormAndEndsEverySession(t *testing.T) {
	c := put(t, enrolled(t), "admin", twoKeyUser())
	before, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(before, []byte("AuthRevision")) || bytes.Contains(before, []byte("CredentialRevisions")) || bytes.Contains(before, []byte(`"Revision":0`)) {
		t.Fatalf("off catalog carries a new field: %s", before)
	}
	s, issuer := revisionSession(t, c, "alice", "key")
	if s.CredentialRevision != 0 || c.VerifySession(s, key(1), issuer, 100) != nil {
		t.Fatal("off session", s.CredentialRevision)
	}
	n, err := c.DisableCredential("admin", mustUser(t, c, "alice").Revision, CredentialDisable{User: "alice", Credential: "second"})
	c = must(t, n, err)
	if c.VerifySession(s, key(1), issuer, 100) == nil {
		t.Fatal("off: a credential change kept the account's other sessions")
	}
	// A caller cannot slip the new fields in while off.
	u := user("bob", false)
	u.AuthRevision = 1
	if _, err := c.PutUser("admin", 0, u); err == nil {
		t.Fatal("off catalog took an AuthRevision")
	}
}

func mustUser(t *testing.T, c Catalog, id string) User {
	t.Helper()
	u, ok := c.User(id)
	if !ok {
		t.Fatal("no user", id)
	}
	return u
}

func TestCredentialRevisionsEndOnlyTheChangedCredentialsSessions(t *testing.T) {
	c := put(t, enrolled(t), "admin", twoKeyUser())
	old, oldIssuer := revisionSession(t, c, "alice", "key")
	c = c.WithCredentialRevisions()
	if !c.CredentialRevisions() || c.WithCredentialRevisions().Revision() != c.Revision() {
		t.Fatal("switch")
	}
	// A session issued before the switch still works.
	if c.VerifySession(old, key(1), oldIssuer, 100) != nil {
		t.Fatal("switch cut a session")
	}
	keySession, issuer := revisionSession(t, c, "alice", "key")
	secondSession, _ := revisionSession(t, c, "alice", "second")
	secondSession.ID = "session-two"
	secondSession = resign(secondSession)
	if keySession.CredentialRevision == 0 || keySession.AccountRevision != mustUser(t, c, "alice").AuthRevision {
		t.Fatal("new session revisions", keySession)
	}
	// Turning one key off ends that key's sessions only.
	n, err := c.DisableCredential("admin", mustUser(t, c, "alice").Revision, CredentialDisable{User: "alice", Credential: "second"})
	c = must(t, n, err)
	u := mustUser(t, c, "alice")
	if u.AuthRevision >= u.Revision {
		t.Fatal("a credential change moved AuthRevision", u.AuthRevision, u.Revision)
	}
	if c.VerifySession(keySession, key(1), issuer, 100) != nil || c.VerifySession(old, key(1), oldIssuer, 100) != nil {
		t.Fatal("disabling one key ended another key's session")
	}
	if c.VerifySession(secondSession, key(1), issuer, 100) == nil {
		t.Fatal("disabled key kept its session")
	}
	// Adding a key ends nothing.
	n, err = c.AddCredential("admin", key(1), u.Revision, CredentialAddition{User: "alice", Credential: CredentialKey{ID: "third", Method: PrivateKey, PublicKey: key(78)}})
	c = must(t, n, err)
	if c.VerifySession(keySession, key(1), issuer, 100) != nil || c.OperationAllowed(keySession, "anything") != nil {
		t.Fatal("adding a key ended a session")
	}
	if !c.SessionLive("alice", keySession.ID, "key", keySession.AccountRevision, keySession.CredentialRevision) {
		t.Fatal("session listing dropped a live session")
	}
	// An account change ends every session.
	u = mustUser(t, c, "alice")
	locked := u
	locked.Credentials, locked.Operations, locked.Revision, locked.AuthRevision = nil, nil, 0, 0
	locked.Username = "alice2"
	n, err = c.PutUser("admin", u.Revision, locked)
	c = must(t, n, err)
	if c.VerifySession(keySession, key(1), issuer, 100) == nil || c.VerifySession(old, key(1), oldIssuer, 100) == nil {
		t.Fatal("an account change kept a session")
	}
}

func TestCredentialRevisionsOldSessionEndsWhenItsCredentialChanges(t *testing.T) {
	c := put(t, enrolled(t), "admin", twoKeyUser())
	old, issuer := revisionSession(t, c, "alice", "second")
	c = c.WithCredentialRevisions()
	n, err := c.DisableCredential("admin", mustUser(t, c, "alice").Revision, CredentialDisable{User: "alice", Credential: "second"})
	c = must(t, n, err)
	if c.VerifySession(old, key(1), issuer, 100) == nil {
		t.Fatal("pre-switch session of a changed credential survived")
	}
	// The same ID made again is a new credential: the old session stays out.
	u := mustUser(t, c, "alice")
	for i := range u.Credentials {
		if u.Credentials[i].ID == "second" {
			u.Credentials = append(u.Credentials[:i], u.Credentials[i+1:]...)
			break
		}
	}
	c = put(t, c, "admin", u)
	n, err = c.AddCredential("admin", key(1), mustUser(t, c, "alice").Revision, CredentialAddition{User: "alice", Credential: CredentialKey{ID: "second", Method: PrivateKey, PublicKey: key(79)}})
	c = must(t, n, err)
	if c.VerifySession(old, key(1), issuer, 100) == nil {
		t.Fatal("a remade credential matched an old session")
	}
}

func TestCredentialRevisionsRoundTripAndRefuseForgedRevisions(t *testing.T) {
	c := put(t, enrolled(t), "admin", twoKeyUser()).WithCredentialRevisions()
	n, err := c.DisableCredential("admin", mustUser(t, c, "alice").Revision, CredentialDisable{User: "alice", Credential: "second"})
	c = must(t, n, err)
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(raw)
	if err != nil || !back.CredentialRevisions() {
		t.Fatal("round trip", err)
	}
	meta, rows, err := c.Rows()
	if err != nil {
		t.Fatal(err)
	}
	if fromRows, err := DecodeRows(meta, rows); err != nil || !fromRows.CredentialRevisions() {
		t.Fatal("rows round trip", err)
	}
	for _, forged := range [][]byte{
		bytes.Replace(raw, []byte(`"CredentialRevisions":true`), []byte(`"CredentialRevisions":false`), 1),
		bytes.Replace(raw, []byte(`"AuthRevision":`), []byte(`"AuthRevision":9`), 1),
	} {
		if bytes.Equal(forged, raw) {
			t.Fatal("forgery did not change the bytes")
		}
		if _, err := Decode(forged); err == nil {
			t.Fatalf("forged catalog decoded: %s", forged)
		}
	}
}

func TestCredentialRevisionsRevokedSessionKeepsItsTombstone(t *testing.T) {
	c := put(t, enrolled(t), "admin", twoKeyUser()).WithCredentialRevisions()
	s, issuer := revisionSession(t, c, "alice", "key")
	n, err := c.RevokeSession("alice", "alice", s.ID, s.AccountRevision)
	c = must(t, n, err)
	n, err = c.DisableCredential("admin", mustUser(t, c, "alice").Revision, CredentialDisable{User: "alice", Credential: "second"})
	c = must(t, n, err)
	if c.VerifySession(s, key(1), issuer, 100) == nil {
		t.Fatal("a credential change dropped a revocation while the session still matches")
	}
}

func TestCredentialRevisionsSelfAdditionBindsTheAccountRevision(t *testing.T) {
	public, private := signingKey(5)
	c := put(t, enrolled(t), "admin", twoKeyUser()).WithCredentialRevisions()
	n, err := c.DisableCredential("admin", mustUser(t, c, "alice").Revision, CredentialDisable{User: "alice", Credential: "second"})
	c = must(t, n, err)
	u := mustUser(t, c, "alice")
	change := CredentialAddition{User: "alice", Credential: CredentialKey{ID: "browser", Method: PrivateKey, PublicKey: public}, Challenge: key(6)}
	change.Proof = ed25519.Sign(private, CredentialAdditionBytes(key(1), u.Revision, change))
	if _, err := c.AddCredential("alice", key(1), u.AuthRevision, change); err != ErrConflict {
		t.Fatal("self addition took the session's AccountRevision as CAS", err)
	}
	if _, err := c.AddCredential("alice", key(1), u.Revision, change); err != nil {
		t.Fatal("self addition", err)
	}
}
