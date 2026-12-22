// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"crypto/tls"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/nodeseal"
)

type keyStore map[nodeseal.Item][]byte

func (s keyStore) Get(it nodeseal.Item) ([]byte, bool) { b, ok := s[it]; return b, ok }
func (s keyStore) Put(it nodeseal.Item, b []byte) error {
	s[it] = bytes.Clone(b)
	return nil
}

// keyView is a committed view with one switch: whether the item's record is
// committed (Current).
type keyView struct {
	seal      map[[32]byte][32]byte
	committed bool
}

func (v *keyView) SealKey(n [32]byte) ([32]byte, bool) { k, ok := v.seal[n]; return k, ok }
func (v *keyView) Current(nodeseal.Item) bool          { return v.committed }
func (v *keyView) IsHolder([32]byte, nodeseal.Item) bool {
	return true
}
func (v *keyView) Held([32]byte) []nodeseal.Item { return nil }

func keyNode(t *testing.T, v *keyView, name byte) *nodeseal.Node {
	t.Helper()
	seed := bytes.Repeat([]byte{name}, 32)
	k, err := nodeseal.NewKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	n := &nodeseal.Node{Self: [32]byte{name}, Key: k, Store: keyStore{}, View: v}
	v.seal[n.Self] = k.Public()
	return n
}

// A hand-over is for an upload that has no committed record yet; it never
// replaces a key the voter already holds, and the same key is acknowledged
// again without being rewritten.
func TestCertKeyHandOverNeverReplacesAHeldOrCommittedKey(t *testing.T) {
	v := &keyView{seal: map[[32]byte][32]byte{}}
	voter, uploader := keyNode(t, v, 1), keyNode(t, v, 2)
	it := certKeyItem(certstore.ID{7})
	key := bytes.Repeat([]byte{5}, 32)
	keyID := sha256.Sum256(key)
	box, err := uploader.Send(voter.Self, it, key)
	if err != nil {
		t.Fatal(err)
	}
	push := certKeyPush{Item: it, KeyID: keyID, Box: box}

	// Committed already: refused, and nothing is stored.
	v.committed = true
	if err := acceptCertKeyPush(voter, uploader.Self, push); err == nil {
		t.Fatal("a hand-over for a committed certificate was accepted")
	}
	if _, ok := voter.Store.Get(it); ok {
		t.Fatal("a refused hand-over left a box")
	}
	v.committed = false
	if err := acceptCertKeyPush(voter, uploader.Self, push); err != nil {
		t.Fatal(err)
	}
	held, _ := voter.Store.Get(it)

	// The same key again: acknowledged, the stored box is untouched.
	again, _ := uploader.Send(voter.Self, it, key)
	if err := acceptCertKeyPush(voter, uploader.Self, certKeyPush{Item: it, KeyID: keyID, Box: again}); err != nil {
		t.Fatal("the same key was refused:", err)
	}
	if now, _ := voter.Store.Get(it); !bytes.Equal(now, held) {
		t.Fatal("an acknowledged hand-over rewrote the held box")
	}

	// Another key under the same item: refused, the held key still opens.
	other := bytes.Repeat([]byte{6}, 32)
	otherID := sha256.Sum256(other)
	swap, _ := uploader.Send(voter.Self, it, other)
	if err := acceptCertKeyPush(voter, uploader.Self, certKeyPush{Item: it, KeyID: otherID, Box: swap}); err == nil {
		t.Fatal("a held key was replaced by another one")
	}
	if got, err := voter.Open(it); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("the held key changed: %x %v", got, err)
	}
}

// Only the one who holds the certificate's private key can hand over its key:
// a fingerprint seen in public cannot be squatted.
func TestCertKeyHandOverNeedsThePrivateKeysProof(t *testing.T) {
	m, _ := rq7Certificate(t, "squat.example")
	pair, err := tls.X509KeyPair(m.Chain, m.Key)
	if err != nil {
		t.Fatal(err)
	}
	signer := pair.PrivateKey.(crypto.Signer)
	id := certstore.ID(sha256.Sum256(pair.Certificate[0]))
	cluster, member := [32]byte{1}, [32]byte{2}
	now := time.Now().Unix()
	sign := func(q certstore.SealRequest) certstore.SealRequest {
		q, err := certstore.SignSealRequest(q, signer)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	good := sign(certstore.SealRequest{Schema: 1, Cluster: cluster, Member: member, ID: id, Leaf: pair.Certificate[0], At: now})
	push := certKeyPush{Item: certKeyItem(id), Possession: good}
	if err := certKeyPossession(push, member, cluster, now); err != nil {
		t.Fatal(err)
	}
	if certKeyPossession(push, [32]byte{3}, cluster, now) == nil {
		t.Fatal("another member could reuse the proof")
	}
	if certKeyPossession(push, member, cluster, now+3600) == nil {
		t.Fatal("a stale proof was accepted")
	}
	if certKeyPossession(certKeyPush{Item: certKeyItem(certstore.ID{9}), Possession: good}, member, cluster, now) == nil {
		t.Fatal("a proof for another certificate was accepted")
	}
	forged := good
	forged.Proof = bytes.Repeat([]byte{1}, 70)
	if certKeyPossession(certKeyPush{Item: push.Item, Possession: forged}, member, cluster, now) == nil {
		t.Fatal("a proof without the private key was accepted")
	}
}
