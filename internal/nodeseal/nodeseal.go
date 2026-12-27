// SPDX-License-Identifier: Apache-2.0

// Package nodeseal is per-node sealing (devel next-version/per-node-sealing.md).
// There is no cluster-wide key: a secret item is held by the nodes the
// committed membership says should hold it, each under its own node key. When
// a node becomes a holder, it pulls the item from a current holder, which opens
// it and seals it to the puller's public key. Only the receiver stores it, and
// the receiver verifies it before it does.
//
// This package knows no item kind. A kind brings its holder rule (a function of
// the committed view), its verifier (a certificate key must match its chain),
// and its Raft record. Nothing here writes Raft.
package nodeseal

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportopen"
	"github.com/jay94ks/seafield/internal/exportseal"
)

// Refusals have fixed words: they reach results and logs, and carry no
// node text, value or box detail.
var (
	ErrNotHolder  = errors.New("nodeseal: the requester is not a holder of this item")
	ErrStale      = errors.New("nodeseal: the item is not at the requested revision")
	ErrMissing    = errors.New("nodeseal: this node does not hold the item")
	ErrUnknown    = errors.New("nodeseal: the peer has no seal key in the committed view")
	ErrRejected   = errors.New("nodeseal: the received item failed its check")
	ErrIncomplete = errors.New("nodeseal: not every held item was received")
)

const sealLabel = "sfc-node-seal-1"

// Item names one sealed secret at one revision.
type Item struct {
	Kind     string
	ID       string
	Revision uint64
}

// Key is a node's seal key. It is derived from the installation seed and never
// leaves the node; the public half goes in the node's member record.
type Key struct {
	private *exportseal.PrivateKey
	public  [32]byte
}

// NewKey derives the seal key from the node identity's Ed25519 seed.
func NewKey(seed []byte) (*Key, error) {
	if len(seed) != 32 {
		return nil, exportseal.ErrSeal
	}
	b, err := hkdf.Key(sha256.New, seed, nil, sealLabel, 32)
	if err != nil {
		return nil, err
	}
	p, err := exportseal.PrivateKeyFromBytes(b)
	clear(b)
	if err != nil {
		return nil, err
	}
	return &Key{private: p, public: p.Public()}, nil
}

// OpenImport opens the box an export holds for voter (this node's identity
// key) with this seal key; the box was sealed to the seal key this node
// published. See exportopen.Open for what it refuses.
func (k *Key) OpenImport(a exportbundle.Adoption, voter [32]byte) ([]byte, error) {
	return exportopen.Open(a, voter, k.private)
}

// Public is the half published in the member record.
func (k *Key) Public() [32]byte { return k.public }

// AAD binds a box to its item, sender and receiver, so it cannot be moved to
// another item, revision or node.
func AAD(it Item, from, to [32]byte) []byte {
	b := make([]byte, 0, len(sealLabel)+len(it.Kind)+len(it.ID)+8+64+4)
	b = append(b, sealLabel...)
	b = append(b, 0)
	b = append(b, it.Kind...)
	b = append(b, 0)
	b = append(b, it.ID...)
	b = append(b, 0)
	b = binary.BigEndian.AppendUint64(b, it.Revision)
	b = append(b, from[:]...)
	return append(b, to[:]...)
}

// Store is a node's local sealed storage: every value in it is a box sealed to
// this node's own key.
type Store interface {
	Get(Item) ([]byte, bool)
	Put(Item, []byte) error
}

// View is what the node's own committed state says. Holders are a function of
// membership and placement, so asking costs no Raft write.
type View interface {
	// SealKey is the seal public key in the member record of a node.
	SealKey(node [32]byte) ([32]byte, bool)
	// Current reports whether the item exists at exactly this revision.
	Current(Item) bool
	// IsHolder reports whether node is a holder of the item.
	IsHolder(node [32]byte, it Item) bool
	// Held lists the items node holds, at their current revisions.
	Held(node [32]byte) []Item
}

// Peer is another node over SFCP: it answers a pull with a box sealed to us.
type Peer interface {
	Offer(ctx context.Context, it Item) ([]byte, error)
}

// Node is one node's sealing state.
type Node struct {
	Self  [32]byte // the node identity key
	Key   *Key
	Store Store
	View  View
}

// Put seals plaintext to this node's own key and stores it. The caller clears
// plaintext afterwards.
func (n *Node) Put(it Item, plaintext []byte) error {
	box, err := exportseal.Seal(n.Key.public, AAD(it, n.Key.public, n.Key.public), plaintext)
	if err != nil {
		return err
	}
	return n.Store.Put(it, box)
}

// Open returns the plaintext of a held item. The caller clears it.
func (n *Node) Open(it Item) ([]byte, error) {
	box, ok := n.Store.Get(it)
	if !ok {
		return nil, ErrMissing
	}
	return exportseal.Open(n.Key.private, AAD(it, n.Key.public, n.Key.public), box)
}

// Offer answers a pull: the requester must be a holder in this node's own
// committed view and the item must be at the revision asked. The plaintext
// lives only inside this call. requester must be the peer ID the transport
// (SFCP) authenticated, never an ID the peer put in its message: the box opens
// only for the registered seal key, so a forged ID leaks nothing, but the
// holder check and the logs would name the wrong node.
func (n *Node) Offer(requester [32]byte, it Item) ([]byte, error) {
	to, ok := n.View.SealKey(requester)
	switch {
	case !ok:
		return nil, ErrUnknown
	case !n.View.Current(it):
		return nil, ErrStale
	case !n.View.IsHolder(requester, it):
		return nil, ErrNotHolder
	}
	plain, err := n.Open(it)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	return exportseal.Seal(to, AAD(it, n.Key.public, to), plain)
}

// Send seals plaintext for target, whether or not this node holds the item
// itself: the first writer of an item (an uploader that is no holder) uses it to
// hand copies to the holders before the item is committed. target must have
// published a seal key. The plaintext is not kept.
func (n *Node) Send(target [32]byte, it Item, plaintext []byte) ([]byte, error) {
	to, ok := n.View.SealKey(target)
	if !ok {
		return nil, ErrUnknown
	}
	return exportseal.Seal(to, AAD(it, n.Key.public, to), plaintext)
}

// Accept opens a box from sender, runs the kind's check, and only then stores
// it under this node's own key.
func (n *Node) Accept(sender [32]byte, it Item, box []byte, verify func(plain []byte) error) error {
	from, ok := n.View.SealKey(sender)
	if !ok {
		return ErrUnknown
	}
	plain, err := exportseal.Open(n.Key.private, AAD(it, from, n.Key.public), box)
	if err != nil {
		return ErrRejected
	}
	defer clear(plain)
	if verify != nil && verify(plain) != nil {
		return ErrRejected
	}
	return n.Put(it, plain)
}

// Pull gets an item this node should hold from the first holder that answers.
func (n *Node) Pull(ctx context.Context, it Item, peers map[[32]byte]Peer, verify func([]byte) error) error {
	var last error = ErrMissing
	for id, p := range peers {
		if id == n.Self {
			continue
		}
		box, err := p.Offer(ctx, it)
		if err != nil {
			last = err
			continue
		}
		if err := n.Accept(id, it, box, verify); err != nil {
			last = err
			continue
		}
		return nil
	}
	return last
}

// Rekey is the operator-recovery path: this node has a new key (and so an
// empty store). It pulls every item the committed view says it holds, and
// reports ErrIncomplete unless every one arrived. The old seed is dropped only
// after Rekey returns nil.
func (n *Node) Rekey(ctx context.Context, peers map[[32]byte]Peer, verify func(Item, []byte) error) error {
	var missed bool
	for _, it := range n.View.Held(n.Self) {
		// A box sealed to an older key is in the store but does not open: it
		// counts as missing and is replaced.
		if plain, err := n.Open(it); err == nil {
			clear(plain)
			continue
		}
		v := func(b []byte) error {
			if verify == nil {
				return nil
			}
			return verify(it, b)
		}
		if n.Pull(ctx, it, peers, v) != nil {
			missed = true
		}
	}
	if missed {
		return ErrIncomplete
	}
	return nil
}

// Fingerprint is the short name of a seal public key for logs and status:
// the first eight bytes of its SHA-256, in hex. Key bytes are never logged.
func Fingerprint(pub [32]byte) string {
	h := sha256.Sum256(pub[:])
	return hex.EncodeToString(h[:8])
}

// SealTo seals plaintext to the node whose seal key is to, from a sender that is
// not a node (an administrator's tool): from is the sender's public key named
// in the box's binding. The box opens only with OpenFrom under the same item,
// from and to.
func SealTo(it Item, from, to [32]byte, plaintext []byte) ([]byte, error) {
	return exportseal.Seal(to, AAD(it, from, to), plaintext)
}

// OpenFrom opens a box that SealTo made for this key. The caller clears the
// plaintext.
func (k *Key) OpenFrom(it Item, from [32]byte, box []byte) ([]byte, error) {
	plain, err := exportseal.Open(k.private, AAD(it, from, k.public), box)
	if err != nil {
		return nil, ErrRejected
	}
	return plain, nil
}
