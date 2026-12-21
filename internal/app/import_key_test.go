// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/identity"
)

// An opened import hands every member the same receiving key (each voter
// derives it from its own copy of the master; a non-voter asks the leader),
// a revoked or never opened cluster gives none, and a new opening is a new
// key. The key a voter derives opens what was sealed to the public one.
func TestImportKeyFromEveryMember(t *testing.T) {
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
	read := func(i int) (reply struct {
		Open     bool
		Epoch    uint64
		Revision uint64
		Public   [32]byte
	}) {
		t.Helper()
		r, err := m.client.ImportKey(ctx, m.Peer(i), m.session)
		if err != nil {
			t.Fatal("import-key from", i, err)
		}
		reply.Open, reply.Epoch, reply.Revision, reply.Public = r.Open, r.Epoch, r.Revision, r.Public
		return reply
	}
	if r := read(0); r.Open || r.Public != ([32]byte{}) {
		t.Fatalf("a cluster that never opened gave a key: %+v", r)
	}
	m.Change(0, "open-1", control.OpenImportKeyAction, 0, control.ImportKeyChange{})
	first := read(0)
	if !first.Open || first.Epoch != 1 || first.Public == ([32]byte{}) {
		t.Fatalf("after open: %+v", first)
	}
	for i := range m.Nodes {
		if r := read(i); r.Public != first.Public || r.Epoch != 1 {
			t.Fatalf("member %d derived another key: %+v", i, r)
		}
	}
	// What is sealed to the shown key opens with the key a voter derives.
	box, err := exportseal.Seal(first.Public, []byte("aad"), []byte("value"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range m.Nodes[:2] {
		key, err := v.deriveImportKey(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := exportseal.Open(key, []byte("aad"), box); err != nil || string(got) != "value" {
			t.Fatal("a voter's own derivation did not open the box", err)
		}
		key.Destroy()
	}
	m.Change(0, "revoke-1", control.RevokeImportKeyAction, first.Revision, control.ImportKeyChange{})
	if r := read(1); r.Open || r.Public != ([32]byte{}) {
		t.Fatalf("a revoked import still gives a key: %+v", r)
	}
	m.Change(0, "open-2", control.OpenImportKeyAction, read(0).Revision, control.ImportKeyChange{})
	if second := read(2); !second.Open || second.Epoch != 2 || second.Public == first.Public {
		t.Fatalf("a new opening gave the old key: %+v", second)
	}
}
