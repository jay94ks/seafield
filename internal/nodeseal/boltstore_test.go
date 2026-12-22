// SPDX-License-Identifier: Apache-2.0

package nodeseal

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/storage"
)

// The bolt store keeps boxes across a reopen, lists a kind in order, deletes,
// and a node can use it as its Store end to end.
func TestBoltStoreKeepsOnlyBoxes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.db")
	db, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	v := &view{seal: map[[32]byte][32]byte{}, rev: map[string]uint64{"c1": 3}, holders: map[string]map[[32]byte]bool{}, kind: "cert-key"}
	a, b := newNode(t, v, "a"), newNode(t, v, "b")
	v.holders["c1"] = map[[32]byte]bool{a.Self: true, b.Self: true}
	b.Store = BoltStore{DB: db}
	if err := a.Put(item, []byte("secret-one")); err != nil {
		t.Fatal(err)
	}
	if err := b.Pull(context.Background(), item, peersFor(b, a), nil); err != nil {
		t.Fatal(err)
	}
	other := Item{Kind: "cert-key", ID: "c0", Revision: 1}
	if err := b.Put(other, []byte("secret-two")); err != nil {
		t.Fatal(err)
	}
	if got := (BoltStore{DB: db}).List("cert-key"); len(got) != 2 || got[0] != other || got[1] != item {
		t.Fatalf("List %v", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	b.Store = BoltStore{DB: db}
	if got, err := b.Open(item); err != nil || string(got) != "secret-one" {
		t.Fatalf("after reopen: %q %v", got, err)
	}
	box, _ := b.Store.Get(item)
	if raw := string(box); len(raw) == 0 || containsAny(raw, "secret-one", "secret-two") {
		t.Fatal("plaintext in the stored box")
	}
	if err := (BoltStore{DB: db}).Delete(item); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Store.Get(item); ok {
		t.Fatal("a deleted item is still there")
	}
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		for i := 0; i+len(x) <= len(s); i++ {
			if s[i:i+len(x)] == x {
				return true
			}
		}
	}
	return false
}
