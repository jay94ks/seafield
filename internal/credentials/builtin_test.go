// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
)

// fakeLedger stands in for the Raft store with the same CAS rules: an
// absent-only put and a once-only consume.
type fakeLedger struct {
	mu      sync.Mutex
	ready   bool
	keys    map[string][]byte   // the data key of each record, as the voters' boxes hold it
	blobs   map[[32]byte][]byte // the sealed payloads, as the voters' stores hold them
	records map[string]BuiltinRecord
	lost    map[string]bool // records a force removal accepted losing
}

func (l *fakeLedger) Lost(_ context.Context, r BuiltinRecord) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lost[r.ID]
}

func (l *fakeLedger) Cluster() [32]byte { return [32]byte{41} }
func (l *fakeLedger) Self() [32]byte    { return [32]byte{42} }
func (l *fakeLedger) Ready() bool       { return l.ready }
func (l *fakeLedger) HandOver(_ context.Context, r BuiltinRecord, key []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil {
		l.keys, l.blobs = map[string][]byte{}, map[[32]byte][]byte{}
	}
	if !r.ValidPayload() {
		return ErrDenied
	}
	l.keys[r.ID] = bytes.Clone(key)
	l.blobs[r.Digest] = bytes.Clone(r.Sealed)
	return nil
}
func (l *fakeLedger) Payload(_ context.Context, r BuiltinRecord) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.blobs[r.Digest]
	if !ok {
		return nil, ErrDenied
	}
	return bytes.Clone(b), nil
}
func (l *fakeLedger) OpenKey(_ context.Context, r BuiltinRecord) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k, ok := l.keys[r.ID]
	if !ok {
		return nil, ErrDenied
	}
	return bytes.Clone(k), nil
}
func (l *fakeLedger) Record(_ context.Context, id string) (BuiltinRecord, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.records[id]
	return r, ok, nil
}
func (l *fakeLedger) Put(_ context.Context, r BuiltinRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.records[r.ID]; ok || !r.Valid(l.Cluster()) || r.Sealer != l.Self() {
		return ErrDenied
	}
	r.Sealed = nil // Raft holds the digest, not the payload
	l.records[r.ID] = r
	return nil
}
func (l *fakeLedger) Consume(_ context.Context, id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.records[id]
	if !ok || r.Consumed {
		return ErrDenied
	}
	r.Consumed = true
	l.records[id] = r
	return nil
}

func TestBuiltinStoreIssuesVerifiesAndConsumesOnceWithoutVault(t *testing.T) {
	ledger := &fakeLedger{ready: true, records: map[string]BuiltinRecord{}}
	b, err := NewBackends(ledger, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.DefaultProfile() != BuiltinProfile {
		t.Fatal("builtin is not the default without an external Vault")
	}
	r := InitialRequest{Schema: 1, Cluster: ledger.Cluster(), Owner: ledger.Self(), Operation: [32]byte{43}, User: "new-user", Username: "new.user", Credential: "first", Profile: BuiltinProfile, Method: access.Token, ExpectedUserRevision: 4, At: time.Now().Unix(), Seconds: 86400}
	if !b.Ready(r.Reference()) {
		t.Fatal("ready voter refused")
	}
	issued, err := b.PrepareInitial(context.Background(), r, nil, "admin-source", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer issued.Destroy()
	if err = b.ObserveInitial(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if _, err = b.PrepareInitial(context.Background(), r, nil, "admin-source", time.Now()); err == nil {
		t.Fatal("second write of the same intent")
	}
	stored, _ := json.Marshal(ledger.records)
	if bytes.Contains(stored, issued.Token) {
		t.Fatal("token in the store")
	}
	for _, blob := range ledger.blobs {
		if bytes.Contains(stored, blob[:16]) || bytes.Contains(stored, []byte(base64.StdEncoding.EncodeToString(blob[:12]))) {
			t.Fatal("the sealed payload is in the Raft record")
		}
	}
	credential := r.CredentialRecord()
	u := access.User{ID: r.User, Username: r.Username, Enabled: true, Credentials: []access.Credential{credential}}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := b.Verify(context.Background(), r.Cluster, u, credential, issued.Token, "login-source", time.Now()); err == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("one-use successes=%d", successes.Load())
	}

	// A node that is not a voter cannot open the record, and says so before
	// any secret is sent.
	ledger.ready = false
	if b.Ready(r.Reference()) {
		t.Fatal("non-voter reported ready")
	}
	ledger.ready = true

	// A record opened with another key, or with changed public binding,
	// fails closed.
	for id, rec := range ledger.records {
		rec.User = "someone-else"
		if _, err := OpenBuiltin(ledger.keys[id], rec); err == nil {
			t.Fatal("rebound record opened")
		}
		if _, err := OpenBuiltin(bytes.Repeat([]byte{6}, 32), ledger.records[id]); err == nil {
			t.Fatal("foreign key opened record")
		}
	}
}

func TestBuiltinProfileNameIsReservedForTheClusterStore(t *testing.T) {
	ledger := &fakeLedger{ready: true, records: map[string]BuiltinRecord{}}
	external := &Backend{stores: map[string]Store{BuiltinProfile: builtinStore{ledger}}, budget: NewBudget()}
	if _, err := NewBackends(ledger, external); err == nil {
		t.Fatal("external store took the builtin name")
	}
	other := &Backend{stores: map[string]Store{"system": builtinStore{ledger}}, budget: NewBudget()}
	b, err := NewBackends(ledger, other)
	if err != nil || b.DefaultProfile() != "system" || !b.Has(BuiltinProfile) {
		t.Fatal("an installed external provider is the default, builtin stays", err)
	}
}

// A record that cannot be opened is a plain denial, unless a removal accepted
// losing it: then the reader says so, still as a denial; and a holder that
// comes back (the record opens) is read as before, mark or not.
func TestLostRecordSaysItWasLost(t *testing.T) {
	ledger := &fakeLedger{ready: true, records: map[string]BuiltinRecord{}, lost: map[string]bool{}}
	store := builtinStore{ledger}
	ref, err := Reference("vault/" + BuiltinProfile + "/o1@1")
	if err != nil {
		t.Fatal(err)
	}
	rec := BuiltinRecord{Schema: 1, Cluster: ledger.Cluster(), ID: BuiltinID("vault/" + BuiltinProfile + "/o1@1"), Reference: "vault/" + BuiltinProfile + "/o1@1"}
	ledger.records[rec.ID] = rec
	if _, err = store.Fetch(context.Background(), ref); !errors.Is(err, ErrDenied) || errors.Is(err, ErrLost) {
		t.Fatalf("an unreadable record that was not lost: %v", err)
	}
	_, plain := store.Fetch(context.Background(), ref)
	ledger.lost[rec.ID] = true
	_, err = store.Fetch(context.Background(), ref)
	if !errors.Is(err, ErrLost) || !errors.Is(err, ErrDenied) {
		t.Fatalf("a lost record was not told apart for the log: %v", err)
	}
	// The outside answer is the denial of a wrong password, word for word.
	if err.Error() != ErrDenied.Error() || err.Error() != plain.Error() {
		t.Fatalf("a lost record answers differently from a denial: %q vs %q", err, plain)
	}
}
