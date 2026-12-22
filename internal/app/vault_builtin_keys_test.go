// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/secrets"
)

type fakeKeyView struct {
	seal    map[[32]byte][32]byte
	voters  map[[32]byte]bool
	current map[nodeseal.Item]bool
}

func (v fakeKeyView) SealKey(n [32]byte) ([32]byte, bool) { k, ok := v.seal[n]; return k, ok }
func (v fakeKeyView) Current(it nodeseal.Item) bool       { return v.current[it] }
func (v fakeKeyView) IsHolder(n [32]byte, it nodeseal.Item) bool {
	return v.current[it] && v.voters[n]
}
func (v fakeKeyView) Held(n [32]byte) []nodeseal.Item { return nil }

type vaultKeyTestNode struct {
	node  *nodeseal.Node
	box   *[]byte
	store *secrets.BuiltinStore
	id    [32]byte
}

func newVaultKeyTestNode(t *testing.T, view *fakeKeyView) vaultKeyTestNode {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	key, err := nodeseal.NewKey(priv.Seed())
	if err != nil {
		t.Fatal(err)
	}
	s, err := secrets.OpenBuiltinStore(filepath.Join(t.TempDir(), "b.db"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	box := new([]byte)
	id := [32]byte(pub)
	n := &nodeseal.Node{Self: id, Key: key, Store: builtinBoxes{store: s, put: box}, View: view}
	view.seal[id] = key.Public()
	return vaultKeyTestNode{node: n, box: box, store: s, id: id}
}

// A data key moves between voters as a box sealed to the receiver's own seal
// key: the receiver checks it is the key the value names before it keeps it,
// and a box of another value's key is refused.
func TestBuiltinDataKeyMovesBetweenVoters(t *testing.T) {
	view := &fakeKeyView{seal: map[[32]byte][32]byte{}, voters: map[[32]byte]bool{}, current: map[nodeseal.Item]bool{}}
	a, b := newVaultKeyTestNode(t, view), newVaultKeyTestNode(t, view)
	view.voters[a.id], view.voters[b.id] = true, true
	key, _ := secrets.NewBuiltinKey()
	other, _ := secrets.NewBuiltinKey()
	v := secrets.BuiltinValue{KeyID: secrets.BuiltinKeyID(key), Sealed: []byte("sealed")}
	it := vaultKeyItem(v.Digest())

	box, err := a.node.Send(b.id, it, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.node.Accept(a.id, it, box, builtinKeyCheck(v)); err != nil {
		t.Fatal("the receiver refused the right key:", err)
	}
	if len(*b.box) == 0 {
		t.Fatal("the box for the receiver's own store was not produced")
	}
	wrong, _ := a.node.Send(b.id, it, other)
	if err = b.node.Accept(a.id, it, wrong, builtinKeyCheck(v)); err == nil {
		t.Fatal("kept a key the value does not name")
	}
	// Before the value is published a holder serves nobody; after, only a voter.
	if err = a.node.Put(it, key); err != nil {
		t.Fatal(err)
	}
	if err = a.store.PutWithBox("w", v, *a.box); err != nil {
		t.Fatal(err)
	}
	if _, err = a.node.Offer(b.id, it); err == nil {
		t.Fatal("served an unpublished value's key")
	}
	view.current[it] = true
	got, err := a.node.Offer(b.id, it)
	if err != nil || len(got) == 0 {
		t.Fatal("a voter was not served", err)
	}
	view.voters[b.id] = false
	if _, err = a.node.Offer(b.id, it); err == nil {
		t.Fatal("a non-voter was served")
	}
	opened, err := a.node.Open(it)
	if err != nil || !bytes.Equal(opened, key) {
		t.Fatal("the holder cannot open its own box", err)
	}
}
