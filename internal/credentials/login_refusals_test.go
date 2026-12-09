// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/identity"
)

// A refusal says why only after the secret matched; a wrong secret for a
// turned-off or expired credential is plain ErrDenied.
func TestVerifyNamesTheRefusalOnlyAfterTheSecretMatched(t *testing.T) {
	cluster := [32]byte{41}
	ref := "vault/system/system/credentials/alice/password@1"
	password := []byte("private-only-password")
	m, err := NewPassword(cluster, "alice", "password", ref, password, bytes.Repeat([]byte{9}, 16), identity.PasswordCost{Memory: 8 * 1024, Iterations: 1, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Destroy()
	off := access.Credential{ID: "password", Method: access.Password, VerifierRef: ref}
	if _, err := m.Verify(cluster, "alice", off, password, 10); !errors.Is(err, ErrCredentialSuspended) || !errors.Is(err, ErrDenied) || !errors.Is(err, access.ErrCredentialSuspended) {
		t.Fatal("turned-off password", err)
	}
	if _, err := m.Verify(cluster, "alice", off, []byte("wrong-password"), 10); err != ErrDenied {
		t.Fatal("a wrong password told why", err)
	}

	tokenRef := "vault/system/system/credentials/alice/robot@1"
	token := []byte(base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	tm, err := NewToken(cluster, "alice", "robot", tokenRef, token, 500, []access.Scope{{Tenant: "first", Actions: []access.Action{access.Read}}})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Destroy()
	robot := access.Credential{ID: "robot", Method: access.Token, VerifierRef: tokenRef, Enabled: true}
	if _, err := tm.Verify(cluster, "alice", robot, token, 500); !errors.Is(err, ErrCredentialExpired) || !errors.Is(err, access.ErrCredentialExpired) {
		t.Fatal("expired token", err)
	}
	other := []byte(base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32)))
	if _, err := tm.Verify(cluster, "alice", robot, other, 500); err != ErrDenied {
		t.Fatal("a wrong token told why", err)
	}
	if _, err := tm.Verify(cluster, "alice", robot, token, 499); err != nil {
		t.Fatal("live token", err)
	}
}

func TestSelectFallsBackToTheOneTurnedOffCredential(t *testing.T) {
	ref := func(id string) string { return "vault/system/system/credentials/alice/" + id + "@1" }
	u := access.User{ID: "alice", Username: "alice", Credentials: []access.Credential{
		{ID: "old", Method: access.Password, VerifierRef: ref("old")},
		{ID: "new", Method: access.Password, VerifierRef: ref("new"), Enabled: true},
	}}
	if c, err := Select(u, access.Password, ""); err != nil || c.ID != "new" {
		t.Fatal("an enabled credential first", c, err)
	}
	u.Credentials[1].Enabled = false
	if _, err := Select(u, access.Password, ""); err == nil {
		t.Fatal("two turned-off credentials were not ambiguous")
	}
	if c, err := Select(u, access.Password, "old"); err != nil || c.ID != "old" {
		t.Fatal("the named turned-off credential", c, err)
	}
	u.Credentials = u.Credentials[:1]
	if c, err := Select(u, access.Password, ""); err != nil || c.ID != "old" {
		t.Fatal("the one turned-off credential", c, err)
	}
}

// A turned-off account is refused with its reason once the token matched,
// and the refusal does not burn the one-time token.
func TestBackendRefusesATurnedOffAccountWithoutBurningTheToken(t *testing.T) {
	ledger := &fakeLedger{ready: true, master: bytes.Repeat([]byte{7}, 32), records: map[string]BuiltinRecord{}}
	b, err := NewBackends(ledger, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := InitialRequest{Schema: 1, Cluster: ledger.Cluster(), Owner: ledger.Self(), Operation: [32]byte{44}, User: "new-user", Username: "new.user", Credential: "first", Profile: BuiltinProfile, Method: access.Token, ExpectedUserRevision: 4, At: time.Now().Unix(), Seconds: 86400}
	issued, err := b.PrepareInitial(context.Background(), r, nil, "admin-source", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer issued.Destroy()
	if err = b.ObserveInitial(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	credential := r.CredentialRecord()
	u := access.User{ID: r.User, Username: r.Username, Credentials: []access.Credential{credential}}
	wrong := []byte(base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32)))
	if _, err := b.Verify(context.Background(), r.Cluster, u, credential, wrong, "login-source", time.Now()); err != ErrDenied {
		t.Fatal("a wrong token told why", err)
	}
	if _, err := b.Verify(context.Background(), r.Cluster, u, credential, issued.Token, "login-source", time.Now()); !errors.Is(err, ErrUserDisabled) || !errors.Is(err, access.ErrUserDisabled) {
		t.Fatal("turned-off account", err)
	}
	u.Enabled = true
	if _, err := b.Verify(context.Background(), r.Cluster, u, credential, issued.Token, "login-source", time.Now()); err != nil {
		t.Fatal("the refusal burned the token", err)
	}
}
