// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/recoverycard"
)

func TestRecoveryCardSealedInBuiltinAndOpenedOnlyForItsBinding(t *testing.T) {
	ledger := &fakeLedger{ready: true, master: bytes.Repeat([]byte{7}, 32), records: map[string]BuiltinRecord{}}
	b, err := NewBackends(ledger, nil)
	if err != nil {
		t.Fatal(err)
	}
	card, err := recoverycard.New(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ref := "vault/builtin/system/credentials/recovery/alice/card-1@1"
	m, err := NewRecoveryCard(ledger.Cluster(), "alice", "card-1", ref, card)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := m.ProtectedBytes()
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := Reference(ref)
	binding := Binding{Reference: ref, User: "alice", Credential: "card-1", Method: access.RecoveryCard, At: 1}
	if err = b.stores[BuiltinProfile].Put(context.Background(), parsed, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", raw, binding); err != nil {
		t.Fatal(err)
	}
	stored, _ := json.Marshal(ledger.records)
	if bytes.Contains(stored, []byte(card.Serial)) || bytes.Contains(stored, card.Values[:]) {
		t.Fatal("card readable in the Raft record")
	}

	credential := access.Credential{ID: "card-1", Method: access.RecoveryCard, VerifierRef: ref, Enabled: true}
	u := access.User{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{credential}}
	got, err := b.RecoveryCard(context.Background(), ledger.Cluster(), u, credential, "source-1", time.Now())
	if err != nil || got != card {
		t.Fatalf("open: %v", err)
	}
	got.Destroy()

	// The card is only for the recovery entrance: a password check on the
	// same record fails, and a changed binding does not open it.
	if _, err := b.Verify(context.Background(), ledger.Cluster(), u, credential, []byte("anything"), "source-1", time.Now()); err == nil {
		t.Fatal("card verified as a password")
	}
	other := credential
	other.ID = "card-2"
	if _, err := b.RecoveryCard(context.Background(), ledger.Cluster(), u, other, "source-1", time.Now()); err == nil {
		t.Fatal("opened under another credential")
	}
	off := credential
	off.Enabled = false
	if _, err := b.RecoveryCard(context.Background(), ledger.Cluster(), u, off, "source-1", time.Now()); err == nil {
		t.Fatal("opened a disabled card")
	}
	password := credential
	password.Method = access.Password
	if _, err := b.RecoveryCard(context.Background(), ledger.Cluster(), u, password, "source-1", time.Now()); err == nil {
		t.Fatal("opened a password credential as a card")
	}
}

func TestRecoveryCardSpendsTheAccountBudget(t *testing.T) {
	ledger := &fakeLedger{ready: true, master: bytes.Repeat([]byte{7}, 32), records: map[string]BuiltinRecord{}}
	b, _ := NewBackends(ledger, nil)
	credential := access.Credential{ID: "card-1", Method: access.RecoveryCard, VerifierRef: "vault/builtin/system/credentials/recovery/alice/card-1@1", Enabled: true}
	u := access.User{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{credential}}
	now := time.Now()
	throttled := false
	for i := 0; i < userBurst+1; i++ {
		_, err := b.RecoveryCard(context.Background(), ledger.Cluster(), u, credential, "source-1", now)
		if errors.Is(err, ErrThrottled) {
			throttled = true
		}
	}
	if !throttled {
		t.Fatal("recovery answers were not throttled")
	}
}

func TestRecoveryWritesAreBoundedPerNode(t *testing.T) {
	b, _ := NewBackends(&fakeLedger{records: map[string]BuiltinRecord{}}, nil)
	now := time.Now()
	allowed := 0
	for i := 0; i < 100; i++ {
		if b.RecoveryWrite(now) {
			allowed++
		}
	}
	if allowed != 30 {
		t.Fatalf("allowed %d recovery writes at once, want 30", allowed)
	}
	if !b.RecoveryWrite(now.Add(2 * time.Second)) {
		t.Fatal("allowance did not refill")
	}
}
