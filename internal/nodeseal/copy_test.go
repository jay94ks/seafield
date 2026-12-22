// SPDX-License-Identifier: Apache-2.0

package nodeseal

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/storage"
)

func copyStore(t *testing.T) BoltStore {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "n.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return BoltStore{DB: db}
}

func copyKey(t *testing.T, b byte) *Key {
	t.Helper()
	k, err := NewKey(bytes.Repeat([]byte{b}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func opensUnder(s BoltStore, k *Key, it Item, want string) bool {
	got, err := (&Node{Key: k, Store: s}).Open(it)
	return err == nil && string(got) == want
}

// Boxes are re-sealed to the successor's key and open under it only, plain items
// are copied as they are, the source stays as it was, and a second run changes
// nothing.
func TestCopyFromCarriesBoxesAndPlainItems(t *testing.T) {
	src, dst := copyStore(t), copyStore(t)
	a, b := copyKey(t, 1), copyKey(t, 2)
	box := Item{Kind: "k-box", ID: "x", Revision: 1}
	if err := (&Node{Key: a, Store: src}).Put(box, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	pl := Item{Kind: "k-plain", ID: "p", Revision: 1}
	if err := src.Put(pl, []byte("ciphertext")); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		r, err := dst.CopyFrom(src, a, b, []string{"k-box"}, []string{"k-plain"})
		if err != nil {
			t.Fatal(err)
		}
		wantCopied, wantPresent := 1, 0
		if i == 1 {
			wantCopied, wantPresent = 0, 1
		}
		if r.Copied["k-box"] != wantCopied || r.Copied["k-plain"] != wantCopied || r.Present["k-box"] != wantPresent || r.Present["k-plain"] != wantPresent || len(r.Lost) != 0 {
			t.Fatal("run", i, r)
		}
	}
	if !opensUnder(dst, b, box, "secret") || opensUnder(dst, a, box, "secret") {
		t.Fatal("the box is not sealed to the successor only")
	}
	if got, ok := dst.Get(pl); !ok || string(got) != "ciphertext" {
		t.Fatal("plain item not copied")
	}
	if !opensUnder(src, a, box, "secret") {
		t.Fatal("the source changed")
	}
}

// Nothing the target holds is replaced, and an item the target dropped (pruned)
// is not brought back by a copy that already ran once: that is the caller's
// marker, but a present item is never overwritten here.
func TestCopyFromNeverReplaces(t *testing.T) {
	src, dst := copyStore(t), copyStore(t)
	a, b := copyKey(t, 1), copyKey(t, 2)
	it := Item{Kind: "k-box", ID: "x", Revision: 1}
	if err := (&Node{Key: a, Store: src}).Put(it, []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := (&Node{Key: b, Store: dst}).Put(it, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.CopyFrom(src, a, b, []string{"k-box"}, nil); err != nil {
		t.Fatal(err)
	}
	if !opensUnder(dst, b, it, "new") {
		t.Fatal("a held item was replaced")
	}
}

// A box that opens under no key (or whose seed is gone) is counted by kind and
// does not stop the others.
func TestCopyFromCountsWhatItCannotOpen(t *testing.T) {
	src, dst := copyStore(t), copyStore(t)
	a, b, other := copyKey(t, 1), copyKey(t, 2), copyKey(t, 3)
	good, bad := Item{Kind: "k-box", ID: "g", Revision: 1}, Item{Kind: "k-box", ID: "b", Revision: 1}
	if err := (&Node{Key: a, Store: src}).Put(good, []byte("g")); err != nil {
		t.Fatal(err)
	}
	if err := (&Node{Key: other, Store: src}).Put(bad, []byte("b")); err != nil {
		t.Fatal(err)
	}
	r, err := dst.CopyFrom(src, a, b, []string{"k-box"}, nil)
	if err != nil || r.Copied["k-box"] != 1 || r.Lost["k-box"] != 1 || !opensUnder(dst, b, good, "g") {
		t.Fatal(r, err)
	}
	dst2 := copyStore(t)
	r, err = dst2.CopyFrom(src, nil, b, []string{"k-box"}, nil)
	if err != nil || r.Lost["k-box"] != 2 || len(r.Copied) != 0 {
		t.Fatal("a missing seed must count every box as lost", r, err)
	}
}

// Two rotations in a row: the second successor gets everything the first one
// had, copied from it alone.
func TestCopyFromChains(t *testing.T) {
	s1, s2, s3 := copyStore(t), copyStore(t), copyStore(t)
	k1, k2, k3 := copyKey(t, 1), copyKey(t, 2), copyKey(t, 3)
	it := Item{Kind: "k-box", ID: "x", Revision: 1}
	if err := (&Node{Key: k1, Store: s1}).Put(it, []byte("v")); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.CopyFrom(s1, k1, k2, []string{"k-box"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s3.CopyFrom(s2, k2, k3, []string{"k-box"}, nil); err != nil {
		t.Fatal(err)
	}
	if !opensUnder(s3, k3, it, "v") || opensUnder(s3, k2, it, "v") || opensUnder(s3, k1, it, "v") {
		t.Fatal("the chained copy is not sealed to the last key only")
	}
}
