// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sealexport"
)

// The seal source opens a builtin credential's verifier on every voter from
// the record sealed in Raft, and refuses a reference that has no record, a
// reference of another item kind and a record written under another
// reference. The error names nothing of the material.
func TestSealSourceOpensBuiltinCredentialVerifier(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedMembers(t, ctx, t.TempDir(), admin, 3, 2)
	for _, r := range m.Nodes[:2] {
		for !r.certificateNative().HasMaster() {
			if ctx.Err() != nil {
				t.Fatal("voter never received the master key")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	ref := "vault/builtin/system/credentials/alice-password@1"
	var receipt [32]byte
	_, _ = rand.Read(receipt[:])
	r0 := m.Nodes[0]
	master, err := r0.certificateMaster()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(master)
	material := []byte("argon2-verifier-bytes")
	rec, err := credentials.SealBuiltin(master, credentials.BuiltinRecord{Schema: 1, Cluster: m.Cluster, ID: credentials.BuiltinID(ref), Reference: ref,
		Receipt: hex.EncodeToString(receipt[:]), User: "alice", Credential: "password", Method: access.Password, At: time.Now().Unix(), Sealer: r0.commandIdentity().Public}, material)
	if err != nil {
		t.Fatal(err)
	}
	if err := (builtinLedger{r0}).Put(ctx, rec); err != nil {
		t.Fatal("put credential record:", err)
	}
	// A voter's own gate: while the cluster is not exportable even a call that
	// skipped every other check (as a patched serving node would) gets nothing
	// from a voter.
	for i, r := range m.Nodes[:2] {
		if _, _, err := r.sealSource(ctx).Open(sealexport.KindCredential, ref); err == nil {
			t.Fatalf("voter %d opened a value while the cluster is not exportable", i)
		}
		if key, _, err := r.sealSource(ctx).ContentKey(); err == nil {
			clear(key)
			t.Fatalf("voter %d gave the content key while the cluster is not exportable", i)
		}
	}
	setClusterExportable(t, ctx, m, 0, true)
	for i, r := range m.Nodes[:2] {
		var key []byte
		for { // the view that turned the setting on reaches a follower a moment later
			if key, _, err = r.sealSource(ctx).ContentKey(); err == nil || ctx.Err() != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil || len(key) != 32 {
			t.Fatalf("voter %d: no content key once exportable: %v", i, err)
		}
		clear(key)
		var got []byte
		var revision uint64
		for { // a follower learns the record from Raft a moment later
			got, revision, err = r.sealSource(ctx).Open(sealexport.KindCredential, ref)
			if err == nil || ctx.Err() != nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil || !bytes.Equal(got, material) || revision != credentialRevision {
			t.Fatalf("voter %d: %q revision %d: %v", i, got, revision, err)
		}
		if _, _, err := r.sealSource(ctx).Open(sealexport.KindCredential, "vault/builtin/system/credentials/bob-password@1"); err == nil {
			t.Fatal("a reference without a record was opened")
		}
		if _, _, err := r.sealSource(ctx).Open(sealexport.KindSecret, ref); err == nil {
			t.Fatal("a credential reference was opened as a secret")
		}
	}
}

// A refusal names the content key when no item is asked for, not an empty item.
func TestSealNameNamesTheContentKeyAndTheItem(t *testing.T) {
	if got := sealName(contentKeyName, ""); got != "content key" {
		t.Fatalf("sealName = %q", got)
	}
	if got := sealName("secrets", "app/db"); got != `secrets "app/db"` {
		t.Fatalf("sealName = %q", got)
	}
}
