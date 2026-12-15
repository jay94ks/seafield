// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
)

func TestSelfPasswordOwnerChecksCurrentAndWritesNew(t *testing.T) {
	ledger := &fakeLedger{ready: true, master: bytes.Repeat([]byte{7}, 32), records: map[string]BuiltinRecord{}}
	b, err := NewBackends(ledger, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, now := context.Background(), time.Now()
	first := InitialRequest{Schema: 1, Cluster: ledger.Cluster(), Owner: ledger.Self(), Operation: [32]byte{61}, User: "alice", Username: "alice", Credential: "pw1", Profile: BuiltinProfile, Method: access.Password, ExpectedUserRevision: 4, At: now.Unix()}
	if _, err = b.PrepareInitial(ctx, first, []byte("first-secret"), "src", now); err != nil {
		t.Fatal(err)
	}
	account := access.User{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{first.CredentialRecord()}}
	// A wrong current password is refused like a refused login, the right
	// one passes, and neither is stored anywhere.
	if err = b.CheckCurrentPassword(ctx, first.Cluster, account, []byte("wrong-secret"), "src", now); !errors.Is(err, ErrDenied) {
		t.Fatal("wrong current password", err)
	}
	if err = b.CheckCurrentPassword(ctx, first.Cluster, account, nil, "src", now); !errors.Is(err, ErrDenied) {
		t.Fatal("empty current password", err)
	}
	if err = b.CheckCurrentPassword(ctx, first.Cluster, account, []byte("first-secret"), "src", now); err != nil {
		t.Fatal("right current password", err)
	}
	// A turned-off password does not open.
	off := account
	off.Credentials = []access.Credential{first.CredentialRecord()}
	off.Credentials[0].Enabled = false
	if err = b.CheckCurrentPassword(ctx, first.Cluster, off, []byte("first-secret"), "src", now); !errors.Is(err, ErrDenied) {
		t.Fatal("turned-off password opened", err)
	}

	next := first
	next.Operation, next.Credential, next.Self = [32]byte{62}, "pw2", true
	if !next.Valid() || !next.NewForm() {
		t.Fatal("new form invalid")
	}
	if _, err = b.PrepareInitial(ctx, next, []byte("12345"), "src", now); err == nil {
		t.Fatal("a 5 code point password written")
	}
	if _, err = b.PrepareInitial(ctx, next, []byte("second-secret"), "src", now); err != nil {
		t.Fatal(err)
	}
	if err = b.ObserveInitial(ctx, next); err != nil {
		t.Fatal(err)
	}

	// The owner's fact says whether it checked the current password, and
	// that cannot be added afterwards or to a request that is not Self.
	pub, priv, _ := ed25519.GenerateKey(nil)
	signed := next
	signed.Owner = [32]byte(pub)
	f, err := SignInitialFactChecked(signed, priv, true)
	if err != nil || !f.Verify() || !f.Checked {
		t.Fatal("checked fact", err)
	}
	f.Checked = false
	if f.Verify() {
		t.Fatal("the Checked flag was dropped from a signed fact")
	}
	if _, err = SignInitialFactChecked(first, priv, true); err == nil {
		t.Fatal("an old-form request carries Checked")
	}
}
