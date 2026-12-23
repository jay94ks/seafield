// SPDX-License-Identifier: Apache-2.0

package nodeseal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

type memStore map[Item][]byte

func (m memStore) Get(it Item) ([]byte, bool)  { b, ok := m[it]; return b, ok }
func (m memStore) Put(it Item, b []byte) error { m[it] = append([]byte(nil), b...); return nil }

// view is one shared committed view: every node asks the same function.
type view struct {
	seal    map[[32]byte][32]byte
	rev     map[string]uint64
	holders map[string]map[[32]byte]bool // by item ID
	kind    string
}

func (v *view) SealKey(n [32]byte) ([32]byte, bool) { k, ok := v.seal[n]; return k, ok }
func (v *view) Current(it Item) bool                { return v.rev[it.ID] == it.Revision && it.Revision != 0 }
func (v *view) IsHolder(n [32]byte, it Item) bool   { return v.holders[it.ID][n] }
func (v *view) Held(n [32]byte) []Item {
	var out []Item
	for id, hs := range v.holders {
		if hs[n] {
			out = append(out, Item{Kind: v.kind, ID: id, Revision: v.rev[id]})
		}
	}
	return out
}

type peer struct {
	n    *Node
	from [32]byte
}

func (p peer) Offer(_ context.Context, it Item) ([]byte, error) { return p.n.Offer(p.from, it) }

func idOf(s string) [32]byte { return sha256.Sum256([]byte(s)) }

func newNode(t *testing.T, v *view, name string) *Node {
	t.Helper()
	seed := idOf("seed-" + name)
	k, err := NewKey(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	n := &Node{Self: idOf(name), Key: k, Store: memStore{}, View: v}
	v.seal[n.Self] = k.Public()
	return n
}

// peersFor is the pulling node's view of the others over a fake SFCP: each
// peer answers as the requester.
func peersFor(requester *Node, others ...*Node) map[[32]byte]Peer {
	m := map[[32]byte]Peer{}
	for _, o := range others {
		m[o.Self] = peer{n: o, from: requester.Self}
	}
	return m
}

var item = Item{Kind: "cert-key", ID: "c1", Revision: 3}

func setup(t *testing.T) (*view, *Node, *Node, *Node) {
	v := &view{seal: map[[32]byte][32]byte{}, rev: map[string]uint64{"c1": 3}, holders: map[string]map[[32]byte]bool{}, kind: "cert-key"}
	a, b, c := newNode(t, v, "a"), newNode(t, v, "b"), newNode(t, v, "c")
	v.holders["c1"] = map[[32]byte]bool{a.Self: true, b.Self: true}
	if err := a.Put(item, []byte("secret-one")); err != nil {
		t.Fatal(err)
	}
	return v, a, b, c
}

func TestKeyIsDerivedAndDistinct(t *testing.T) {
	s1, s2 := idOf("x"), idOf("y")
	a, _ := NewKey(s1[:])
	a2, _ := NewKey(s1[:])
	b, _ := NewKey(s2[:])
	if a.Public() != a2.Public() || a.Public() == b.Public() {
		t.Fatal("the seal key must follow the seed alone")
	}
	if _, err := NewKey(s1[:5]); err == nil {
		t.Fatal("a short seed made a key")
	}
}

func TestMoveToANewHolder(t *testing.T) {
	v, a, b, c := setup(t)
	v.holders["c1"][c.Self] = true
	var checked []byte
	err := c.Pull(context.Background(), item, peersFor(c, a, b), func(p []byte) error { checked = append([]byte(nil), p...); return nil })
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Open(item)
	if err != nil || string(got) != "secret-one" || string(checked) != "secret-one" {
		t.Fatalf("got %q err %v checked %q", got, err, checked)
	}
	// The stored box is sealed to c alone: a's key does not open it.
	box, _ := c.Store.Get(item)
	if bytes.Contains(box, []byte("secret-one")) {
		t.Fatal("plaintext in the stored box")
	}
	if _, err := (&Node{Self: a.Self, Key: a.Key, Store: memStore{item: box}, View: v}).Open(item); err == nil {
		t.Fatal("another node's key opened c's box")
	}
}

func TestOnlyAHolderIsAnswered(t *testing.T) {
	_, a, _, c := setup(t)
	if _, err := a.Offer(c.Self, item); !errors.Is(err, ErrNotHolder) {
		t.Fatalf("a non-holder was answered: %v", err)
	}
	if _, err := a.Offer(idOf("nobody"), item); !errors.Is(err, ErrUnknown) {
		t.Fatalf("an unknown node was answered: %v", err)
	}
}

func TestStaleRevisionIsRefused(t *testing.T) {
	v, a, _, c := setup(t)
	v.holders["c1"][c.Self] = true
	old := item
	old.Revision = 2
	if _, err := a.Offer(c.Self, old); !errors.Is(err, ErrStale) {
		t.Fatalf("a stale revision was answered: %v", err)
	}
}

func TestABoxCannotMoveToAnotherItemOrNode(t *testing.T) {
	v, a, b, c := setup(t)
	v.holders["c1"][c.Self] = true
	v.rev["c2"], v.holders["c2"] = 3, map[[32]byte]bool{a.Self: true, c.Self: true, b.Self: true}
	box, err := a.Offer(c.Self, item)
	if err != nil {
		t.Fatal(err)
	}
	other := Item{Kind: "cert-key", ID: "c2", Revision: 3}
	if err := c.Accept(a.Self, other, box, nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("a box was taken for another item: %v", err)
	}
	if err := b.Accept(a.Self, item, box, nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("a box was opened by another node: %v", err)
	}
	if err := c.Accept(b.Self, item, box, nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("a box was taken as from another sender: %v", err)
	}
	if _, ok := c.Store.Get(item); ok {
		t.Fatal("a refused box was stored")
	}
}

func TestAFailedCheckStoresNothing(t *testing.T) {
	v, a, b, c := setup(t)
	v.holders["c1"][c.Self] = true
	box, _ := a.Offer(c.Self, item)
	if err := c.Accept(a.Self, item, box, func([]byte) error { return errors.New("not the chain's key") }); !errors.Is(err, ErrRejected) {
		t.Fatalf("a failed check was accepted: %v", err)
	}
	if _, ok := c.Store.Get(item); ok {
		t.Fatal("an item that failed its check was stored")
	}
	_ = b
}

func TestPullSkipsADeadHolder(t *testing.T) {
	v, a, b, c := setup(t)
	v.holders["c1"][c.Self] = true
	b.Store = memStore{} // b lost it
	if err := c.Pull(context.Background(), item, peersFor(c, b, a), nil); err != nil {
		t.Fatalf("a live holder was not used: %v", err)
	}
}

func TestLosingAHolderKeepsTheItem(t *testing.T) {
	v, a, b, c := setup(t)
	if err := b.Pull(context.Background(), item, peersFor(b, a), nil); err != nil {
		t.Fatal(err)
	}
	delete(v.holders["c1"], a.Self) // a is gone
	v.holders["c1"][c.Self] = true
	if err := c.Pull(context.Background(), item, peersFor(c, b), nil); err != nil {
		t.Fatalf("the item was lost with its first holder: %v", err)
	}
	if got, _ := c.Open(item); string(got) != "secret-one" {
		t.Fatalf("got %q", got)
	}
}

func TestRekeyRePullsEveryItemBeforeTheOldSeedGoes(t *testing.T) {
	v, a, b, _ := setup(t)
	v.rev["c2"], v.holders["c2"] = 1, map[[32]byte]bool{a.Self: true, b.Self: true}
	two := Item{Kind: "cert-key", ID: "c2", Revision: 1}
	if err := a.Put(two, []byte("secret-two")); err != nil {
		t.Fatal(err)
	}
	if err := b.Pull(context.Background(), item, peersFor(b, a), nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Pull(context.Background(), two, peersFor(b, a), nil); err != nil {
		t.Fatal(err)
	}
	// b is re-keyed: new seed, empty store, same node identity.
	seed := idOf("new-seed-b")
	nk, _ := NewKey(seed[:])
	nb := &Node{Self: b.Self, Key: nk, Store: memStore{}, View: v}
	v.seal[b.Self] = nk.Public()

	// Only one item can be reached: Rekey must say it is incomplete.
	partial := peersFor(nb, a)
	a.Store = memStore{item: a.Store.(memStore)[item]}
	if err := nb.Rekey(context.Background(), partial, nil); !errors.Is(err, ErrIncomplete) {
		t.Fatalf("a partial re-key reported done: %v", err)
	}
	// Restore a, finish.
	if err := a.Put(two, []byte("secret-two")); err != nil {
		t.Fatal(err)
	}
	if err := nb.Rekey(context.Background(), partial, nil); err != nil {
		t.Fatal(err)
	}
	for it, want := range map[Item]string{item: "secret-one", two: "secret-two"} {
		if got, err := nb.Open(it); err != nil || string(got) != want {
			t.Fatalf("%v: %q %v", it, got, err)
		}
	}
	// The old key opens nothing the new store holds.
	for it := range nb.Store.(memStore) {
		box, _ := nb.Store.Get(it)
		old := &Node{Self: b.Self, Key: b.Key, Store: memStore{it: box}, View: v}
		if _, err := old.Open(it); err == nil {
			t.Fatal("the old seed still opens a re-keyed item")
		}
	}
}

func TestEveryRefusalIsAFixedWord(t *testing.T) {
	for _, e := range []error{ErrNotHolder, ErrStale, ErrMissing, ErrUnknown, ErrRejected, ErrIncomplete} {
		if bytes.Contains([]byte(e.Error()), []byte("secret")) {
			t.Fatalf("%v", e)
		}
	}
}

// A store that still holds boxes sealed to the old key is not "already held":
// Rekey replaces them, because they do not open under the new key.
func TestRekeyReplacesBoxesSealedToTheOldKey(t *testing.T) {
	v, a, b, _ := setup(t)
	if err := b.Pull(context.Background(), item, peersFor(b, a), nil); err != nil {
		t.Fatal(err)
	}
	seed := idOf("new-seed-b2")
	nk, _ := NewKey(seed[:])
	nb := &Node{Self: b.Self, Key: nk, Store: b.Store, View: v} // the old box is still there
	v.seal[b.Self] = nk.Public()
	if _, err := nb.Open(item); err == nil {
		t.Fatal("a box sealed to the old key opened under the new one")
	}
	if err := nb.Rekey(context.Background(), peersFor(nb, a), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := nb.Open(item); err != nil || string(got) != "secret-one" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestFingerprintNamesAKeyWithoutRevealingIt(t *testing.T) {
	a, b := idOf("fp-a"), idOf("fp-b")
	fa, fb := Fingerprint(a), Fingerprint(b)
	if len(fa) != 16 || fa == fb || fa != Fingerprint(a) || bytes.Contains([]byte(fa), []byte(hex.EncodeToString(a[:4]))) {
		t.Fatalf("fingerprint %s %s", fa, fb)
	}
}

func TestHoldersSkipNodesWithoutASealKey(t *testing.T) {
	a, b, c := idOf("h-a"), idOf("h-b"), idOf("h-c")
	holders, skipped := Holders([]Candidate{{b, true}, {c, false}, {a, true}, {b, true}})
	if len(holders) != 2 || len(skipped) != 1 || skipped[0] != c {
		t.Fatalf("holders %v skipped %v", holders, skipped)
	}
	if bytes.Compare(holders[0][:], holders[1][:]) >= 0 {
		t.Fatal("holders are not in key order")
	}
	for _, n := range []struct{ cands, floor int }{{0, 0}, {1, 1}, {2, 2}, {3, 3}, {7, 3}} {
		if Floor(n.cands) != n.floor {
			t.Fatalf("Floor(%d) = %d, want %d", n.cands, Floor(n.cands), n.floor)
		}
	}
	// A holder leaves only while the rest stay at the floor of the rest.
	for _, n := range []struct {
		have, cands int
		ok          bool
	}{{3, 3, true}, {3, 5, false}, {4, 5, true}, {2, 2, true}, {1, 1, true}, {2, 3, false}} {
		if CanRemove(n.have, n.cands) != n.ok {
			t.Fatalf("CanRemove(%d of %d) = %v, want %v", n.have, n.cands, !n.ok, n.ok)
		}
	}
}

// A writer that is no holder hands the first copies to holders before the item
// is committed; only the named target opens the box, and a target that
// published no seal key cannot be sent to.
func TestSendFromANonHolderReachesOnlyTheTarget(t *testing.T) {
	v, _, b, c := setup(t) // c is no holder and holds nothing
	d := newNode(t, v, "d")
	box, err := c.Send(b.Self, item, []byte("fresh-key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Accept(c.Self, item, box, nil); err == nil {
		t.Fatal("a node that was not the target opened the box")
	}
	if err := b.Accept(c.Self, item, box, func(p []byte) error {
		if string(p) != "fresh-key" {
			return ErrRejected
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Open(item); err != nil || string(got) != "fresh-key" {
		t.Fatalf("the target did not keep it: %q %v", got, err)
	}
	delete(v.seal, b.Self)
	if _, err := c.Send(b.Self, item, []byte("x")); err != ErrUnknown {
		t.Fatalf("send to a node without a seal key = %v, want ErrUnknown", err)
	}
}

// A holder that pulled its box once opens it on its own: with every other
// holder gone it still reads the key (a gateway serving TLS with all voters
// down), and a node that was never a holder gets nothing from them either way.
func TestAHolderOpensItsOwnBoxWithEveryOtherHolderGone(t *testing.T) {
	v, a, b, c := setup(t)
	gateway := newNode(t, v, "gateway")
	v.holders["c1"][gateway.Self] = true
	if err := gateway.Pull(context.Background(), item, peersFor(gateway, a, b), nil); err != nil {
		t.Fatal(err)
	}
	// All voters are down: nothing to ask, nothing needed.
	if got, err := gateway.Open(item); err != nil || string(got) != "secret-one" {
		t.Fatalf("the gateway's own box did not open: %q %v", got, err)
	}
	if err := c.Pull(context.Background(), item, peersFor(c, a, b), nil); err == nil {
		t.Fatal("a node that is no holder got the key")
	}
	if _, err := c.Open(item); err == nil {
		t.Fatal("a node that is no holder has a box")
	}
}

// A box an administrator's tool sealed to a node opens only on that node, for
// that item and sender.
func TestSealToOpensOnlyForItsItemSenderAndNode(t *testing.T) {
	a, err := NewKey(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewKey(bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	it := Item{Kind: "archive-key", ID: "x", Revision: 1}
	from := [32]byte{9}
	box, err := SealTo(it, from, a.Public(), []byte("k"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.OpenFrom(it, from, box)
	if err != nil || string(got) != "k" {
		t.Fatal("the target cannot open it", err)
	}
	if _, err := b.OpenFrom(it, from, box); err == nil {
		t.Fatal("another node opened it")
	}
	if _, err := a.OpenFrom(Item{Kind: "archive-key", ID: "y", Revision: 1}, from, box); err == nil {
		t.Fatal("opened for another item")
	}
	if _, err := a.OpenFrom(it, [32]byte{8}, box); err == nil {
		t.Fatal("opened for another sender")
	}
}
