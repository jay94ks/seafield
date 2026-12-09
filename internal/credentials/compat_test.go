// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
)

func TestCompatPasswordShape(t *testing.T) {
	for p, want := range map[string]bool{"secret": true, "비밀번호여섯": true, "short": false, "sfr_abcdef": false, "with\nnewline": false, string([]byte{0xff, 1, 2, 3, 4, 5}): false} {
		if ValidCompatPassword([]byte(p)) != want {
			t.Fatal(p, want)
		}
	}
}

// fresh is another backend on the same ledger, so the login budget of one
// check does not throttle the next.
func fresh(t *testing.T, ledger *fakeLedger) *Backend {
	t.Helper()
	b, err := NewBackends(ledger, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCompatPasswordWriteObserveAndVerify(t *testing.T) {
	ledger := &fakeLedger{ready: true, master: bytes.Repeat([]byte{7}, 32), records: map[string]BuiltinRecord{}}
	b, err := NewBackends(ledger, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, now := context.Background(), time.Now()
	// The account password, written as an initial password.
	ir := InitialRequest{Schema: 1, Cluster: ledger.Cluster(), Owner: ledger.Self(), Operation: [32]byte{43}, User: "alice", Username: "alice", Credential: "password", Profile: BuiltinProfile, Method: access.Password, ExpectedUserRevision: 4, At: now.Unix()}
	if _, err = b.PrepareInitial(ctx, ir, []byte("account-secret"), "src", now); err != nil {
		t.Fatal(err)
	}
	u := access.User{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{ir.CredentialRecord()}}
	r := CompatRequest{Schema: 1, Cluster: ledger.Cluster(), Owner: ledger.Self(), Operation: [32]byte{44}, User: "alice", Username: "alice", Credential: "docker", ExpectedUserRevision: 5, At: now.Unix(), Purposes: []string{"registry"}, Tenants: []string{"first"}}
	if err = b.PrepareCompat(ctx, r, u, []byte("account-secret"), "src", now); !errors.Is(err, ErrSameAsAccount) {
		t.Fatal("the account password as a compat password", err)
	}
	if err = b.PrepareCompat(ctx, r, u, []byte("sfr_looks-like-a-token"), "src", now); err == nil {
		t.Fatal("a token-shaped password")
	}
	if err = b.ObserveCompat(ctx, r); err == nil {
		t.Fatal("observed before the write")
	}
	if err = b.PrepareCompat(ctx, r, u, []byte("docker-secret"), "src", now); err != nil {
		t.Fatal(err)
	}
	if err = b.ObserveCompat(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err = b.PrepareCompat(ctx, r, u, []byte("docker-secret"), "src", now); err == nil {
		t.Fatal("second write of the same intent")
	}
	stored, _ := json.Marshal(ledger.records)
	if bytes.Contains(stored, []byte("docker-secret")) {
		t.Fatal("password in the store")
	}
	rec := ledger.records[BuiltinID(r.Reference())]
	if rec.Method != access.Password {
		t.Fatal("the builtin record is not a password record", rec.Method)
	}
	c := r.CredentialRecord()
	u.Credentials = append(u.Credentials, c)
	if err = fresh(t, ledger).VerifyCompat(ctx, r.Cluster, u, c, []byte("docker-secret"), "src", now); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"account-secret", "docker-secreT"} {
		if err = fresh(t, ledger).VerifyCompat(ctx, r.Cluster, u, c, []byte(wrong), "src", now); !errors.Is(err, ErrDenied) || errors.Is(err, ErrCredentialSuspended) {
			t.Fatal("wrong password", wrong, err)
		}
	}
	expired := c
	expired.ExpiresAt = now.Unix() - access.ClockSkew() - 1
	if err = fresh(t, ledger).VerifyCompat(ctx, r.Cluster, u, expired, []byte("docker-secret"), "src", now); !errors.Is(err, ErrCredentialExpired) {
		t.Fatal("expired", err)
	}
	expired.ExpiresAt = now.Unix() - 10
	if err = fresh(t, ledger).VerifyCompat(ctx, r.Cluster, u, expired, []byte("docker-secret"), "src", now); err != nil {
		t.Fatal("within the clock skew", err)
	}
	off := c
	off.Enabled = false
	if err = fresh(t, ledger).VerifyCompat(ctx, r.Cluster, u, off, []byte("docker-secret"), "src", now); !errors.Is(err, ErrCredentialSuspended) {
		t.Fatal("turned off", err)
	}
	u.Enabled = false
	if err = fresh(t, ledger).VerifyCompat(ctx, r.Cluster, u, c, []byte("docker-secret"), "src", now); !errors.Is(err, ErrUserDisabled) {
		t.Fatal("account off", err)
	}
	if err = fresh(t, ledger).VerifyCompat(ctx, r.Cluster, u, ir.CredentialRecord(), []byte("account-secret"), "src", now); err == nil {
		t.Fatal("the account password through the compat check")
	}
	f, err := SignCompatFact(r, nil)
	if err == nil || f.Verify() {
		t.Fatal("unsigned fact")
	}
}
