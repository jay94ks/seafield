// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/hex"
	"errors"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/secrets"
)

// Builtin vault values (secret values and password verifiers) are sealed with
// one random data key K per write. The value stays as it always was: its
// sealed bytes are the same on every voter and their digest is what Raft holds.
// K is what each voter keeps, in a box sealed to its own node seal key beside
// the value (devel/next-version/per-node-sealing-step3.md). No key is shared
// by the cluster: a voter that has no box pulls K from a holder, which
// seals it to the requester's published seal key.

const vaultKeyKind = "vault-key"

// vaultKeyItem names the data key of the value with digest d. A digest binds
// one revision, so the item's revision is fixed.
func vaultKeyItem(d [32]byte) nodeseal.Item {
	return nodeseal.Item{Kind: vaultKeyKind, ID: hex.EncodeToString(d[:]), Revision: 1}
}

func vaultKeyDigest(it nodeseal.Item) ([32]byte, bool) {
	raw, err := hex.DecodeString(it.ID)
	if it.Kind != vaultKeyKind || it.Revision != 1 || err != nil || len(raw) != 32 {
		return [32]byte{}, false
	}
	return [32]byte(raw), true
}

// vaultKeyView is a node's committed view of who holds which builtin value:
// every current voter holds every published revision.
type vaultKeyView struct {
	policy  control.Policy
	state   state.State
	members membership.Directory
	digests map[[32]byte]bool
}

func (r *Runtime) vaultKeyView(view cluster.View) (vaultKeyView, error) {
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return vaultKeyView{}, err
	}
	vault, err := r.controlPolicy.Vault(view.State)
	if err != nil {
		return vaultKeyView{}, err
	}
	digests := map[[32]byte]bool{}
	for _, tree := range vault.Trees {
		for _, h := range tree.BuiltinHoldings() {
			digests[h.Digest] = true
		}
	}
	return vaultKeyView{policy: r.controlPolicy, state: view.State, members: members, digests: digests}, nil
}

func (v vaultKeyView) SealKey(node [32]byte) ([32]byte, bool) {
	return v.policy.NodeSealKey(v.state, node)
}

func (v vaultKeyView) Current(it nodeseal.Item) bool {
	d, ok := vaultKeyDigest(it)
	return ok && v.digests[d]
}

func (v vaultKeyView) IsHolder(node [32]byte, it nodeseal.Item) bool {
	return v.Current(it) && v.members.VoterKey(node)
}

func (v vaultKeyView) Held(node [32]byte) []nodeseal.Item {
	if !v.members.VoterKey(node) {
		return nil
	}
	out := make([]nodeseal.Item, 0, len(v.digests))
	for d := range v.digests {
		out = append(out, vaultKeyItem(d))
	}
	return out
}

// builtinBoxes is the box store of one node over its builtin store. A box is
// only written together with its value (BuiltinStore.PutWithBox), so Put here
// keeps the box for the caller to store with the value.
type builtinBoxes struct {
	store *secrets.BuiltinStore
	put   *[]byte
}

func (b builtinBoxes) Get(it nodeseal.Item) ([]byte, bool) {
	d, ok := vaultKeyDigest(it)
	if !ok || b.store == nil {
		return nil, false
	}
	return b.store.Box(d)
}

func (b builtinBoxes) Put(it nodeseal.Item, box []byte) error {
	if _, ok := vaultKeyDigest(it); !ok || b.put == nil {
		return errors.New("builtin box")
	}
	*b.put = append([]byte(nil), box...)
	return nil
}

// vaultKeyNode is this node's sealing state for builtin values. view may be
// nil (opening a box already held needs none). The returned box is set by a
// Put or Accept on the node: the caller stores it with the value.
func (r *Runtime) vaultKeyNode(view *vaultKeyView) (*nodeseal.Node, *[]byte, error) {
	key, err := nodeseal.NewKey(r.Identity.Private.Seed())
	if err != nil {
		return nil, nil, err
	}
	box := new([]byte)
	n := &nodeseal.Node{Self: r.Identity.Public, Key: key, Store: builtinBoxes{store: r.vault.builtin, put: box}}
	if view != nil {
		n.View = *view
	}
	return n, box, nil
}

// openBuiltinKey is the data key of v from this node's own box.
func (r *Runtime) openBuiltinKey(v secrets.BuiltinValue) ([]byte, error) {
	n, _, err := r.vaultKeyNode(nil)
	if err != nil {
		return nil, err
	}
	key, err := n.Open(vaultKeyItem(v.Digest()))
	if err != nil {
		return nil, err
	}
	if secrets.BuiltinKeyID(key) != v.KeyID {
		clear(key)
		return nil, secrets.ErrBuiltin
	}
	return key, nil
}

// builtinKeyCheck is the kind's check on a data key before it is kept: it must
// be the key the value names.
func builtinKeyCheck(v secrets.BuiltinValue) func([]byte) error {
	return func(plain []byte) error {
		if len(plain) != 32 || secrets.BuiltinKeyID(plain) != v.KeyID {
			return secrets.ErrBuiltin
		}
		return nil
	}
}
