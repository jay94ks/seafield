// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Some secrets are Raft records whose ciphertext is sealed with a random data
// key K (a user credential's verifier, a provider account's key pair). K is in
// no Raft record: each voter keeps it in a box sealed to its own node key, and
// a voter that lacks it pulls it from another voter. This file moves K between
// voters over the VaultValue purpose (devel/next-version/per-node-sealing-step3.md).

const (
	credentialKeyKind = "credential-key"
	providerKeyKind   = "provider-key"
	// The payload a key opens is stored beside the box, by the sha256 of the
	// payload: Raft keeps that digest, never the payload.
	credentialPayloadKind = "credential-payload"
	providerPayloadKind   = "provider-payload"
	// maxDataPayload bounds one sealed payload on the wire.
	maxDataPayload = 64 << 10
)

// payloadItem names the sealed payload of the data key item key with digest.
func payloadItem(key nodeseal.Item, digest [32]byte) nodeseal.Item {
	kind := credentialPayloadKind
	if key.Kind == providerKeyKind {
		kind = providerPayloadKind
	}
	return nodeseal.Item{Kind: kind, ID: key.ID + "/" + hex.EncodeToString(digest[:]), Revision: 1}
}

// credentialKeyItem names the data key of the builtin credential record id.
func credentialKeyItem(id string) nodeseal.Item {
	return nodeseal.Item{Kind: credentialKeyKind, ID: id, Revision: 1}
}

// providerKeyItem names the data key of a provider account credential by the
// key's public ID.
func providerKeyItem(keyID [32]byte) nodeseal.Item {
	return nodeseal.Item{Kind: providerKeyKind, ID: hex.EncodeToString(keyID[:]), Revision: 1}
}

// dataKeyPush hands one voter the data key of an item in a box sealed to it.
type dataKeyPush struct {
	Item  nodeseal.Item
	KeyID [32]byte
	Box   []byte
	// Payload is the sealed payload the key opens and Digest its sha256.
	Payload []byte
	Digest  [32]byte
}

// dataKeyPull asks a voter for the data key of an item, sealed to the caller,
// or with Payload for the sealed payload that the committed record names.
type dataKeyPull struct {
	Item    nodeseal.Item
	Payload bool `json:",omitempty"`
}

// dataKeyView is a node's committed view of the data keys: a key is current
// while a committed record names it, and every current voter holds every
// current key.
type dataKeyView struct {
	policy  control.Policy
	state   state.State
	members membership.Directory
}

func (r *Runtime) dataKeyView(view cluster.View) (dataKeyView, error) {
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return dataKeyView{}, err
	}
	return dataKeyView{policy: r.controlPolicy, state: view.State, members: members}, nil
}

func (v dataKeyView) SealKey(node [32]byte) ([32]byte, bool) {
	return v.policy.NodeSealKey(v.state, node)
}

// Digest is the digest of the sealed payload that the committed record of the
// key item it names.
func (v dataKeyView) Digest(it nodeseal.Item) ([32]byte, bool) {
	switch it.Kind {
	case credentialKeyKind:
		r, found, err := v.policy.BuiltinCredential(v.state, it.ID)
		return r.Digest, err == nil && found
	case providerKeyKind:
		accounts, err := v.policy.ProviderAccounts(v.state)
		if err != nil {
			return [32]byte{}, false
		}
		for _, a := range accounts.Accounts {
			if providerKeyItem(a.Credential.KeyID) == it {
				return a.Credential.Digest, true
			}
		}
	}
	return [32]byte{}, false
}

func (v dataKeyView) Current(it nodeseal.Item) bool {
	_, found := v.Digest(it)
	return found
}

func (v dataKeyView) IsHolder(node [32]byte, it nodeseal.Item) bool {
	return v.members.VoterKey(node) && v.Current(it)
}

func (v dataKeyView) Held([32]byte) []nodeseal.Item { return nil }

func (r *Runtime) dataKeyNode(view *dataKeyView) (*nodeseal.Node, error) {
	if r.Identity == nil || r.reports == nil {
		return nil, nodeseal.ErrNotHolder
	}
	key, err := nodeseal.NewKey(r.Identity.Private.Seed())
	if err != nil {
		return nil, err
	}
	n := &nodeseal.Node{Self: r.Identity.Public, Key: key, Store: nodeseal.BoltStore{DB: r.reports}}
	if view != nil {
		n.View = *view
	}
	return n, nil
}

func dataKeyCheck(keyID [32]byte) func([]byte) error {
	return func(plain []byte) error {
		if len(plain) != 32 || sha256.Sum256(plain) != keyID {
			return nodeseal.ErrRejected
		}
		return nil
	}
}

// handOverDataKey stores key in this voter's own box and the payload it opens
// in this voter's store, and gives both to the other voters (the key sealed to
// each voter's own published seal key), before the record that names the
// digest is written. It fails unless nodeseal.Floor of the voters hold them.
func (r *Runtime) handOverDataKey(ctx context.Context, it nodeseal.Item, key, payload []byte, fence *dataFence) error {
	digest := sha256.Sum256(payload)
	if len(payload) == 0 || len(payload) > maxDataPayload {
		return nodeseal.ErrRejected
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return sfcp.ErrAdmission
	}
	v, err := r.dataKeyView(view)
	if err != nil {
		return err
	}
	node, err := r.dataKeyNode(&v)
	if err != nil {
		return err
	}
	if !v.members.VoterKey(node.Self) {
		return nodeseal.ErrNotHolder
	}
	if v.Current(it) {
		// A record that exists keeps its key.
		return nodeseal.ErrRejected
	}
	// Journaled before anything is pushed, so a write that never commits can be
	// told to the voters later.
	keyID := sha256.Sum256(key)
	if err = r.dataHandOverBegun(it, digest, keyID, fence); err != nil {
		return err
	}
	if err = node.Put(it, key); err != nil {
		return err
	}
	if err = (nodeseal.BoltStore{DB: r.reports}).Put(payloadItem(it, digest), payload); err != nil {
		return err
	}
	var voters []nodeseal.Candidate
	for _, e := range v.members.Entries {
		k, err := identity.ParseKey(e.CurrentPeer().Key)
		if err != nil || !v.members.VoterKey(k) {
			continue
		}
		_, has := v.policy.NodeSealKey(v.state, k)
		voters = append(voters, nodeseal.Candidate{Node: k, HasSeal: has})
	}
	holders, skipped := nodeseal.Holders(voters)
	if len(skipped) > 0 {
		logsub.Changed(logsub.Engine, "data-key-no-seal", "%d voter(s) have no seal key published and hold no data key yet", len(skipped))
	} else {
		logsub.ClearChanged(logsub.Engine, "data-key-no-seal")
	}
	need, acks := nodeseal.Floor(len(voters)), 1
	for _, peer := range r.voterPeers(v.members) {
		h := [32]byte(peer.Key)
		if !contains32(holders, h) {
			continue
		}
		box, err := node.Send(h, it, key)
		if err != nil {
			continue
		}
		body, err := json.Marshal(builtinValueRequest{Schema: 1, KeyPush: &dataKeyPush{Item: it, KeyID: keyID, Box: box, Payload: payload, Digest: digest}})
		if err != nil {
			return err
		}
		call, cancel := context.WithTimeout(ctx, certificateVoterWait)
		_, err = r.callVaultValue(call, peer, body)
		cancel()
		if err == nil {
			acks++
		}
	}
	if acks < need {
		return fmt.Errorf("data key: %d of %d voters hold it: %w", acks, need, nodeseal.ErrIncomplete)
	}
	return nil
}

func contains32(list [][32]byte, k [32]byte) bool {
	for _, x := range list {
		if x == k {
			return true
		}
	}
	return false
}

// openDataKey is the data key of it: from this node's own box, or else pulled
// from another voter and kept. The caller clears it.
func (r *Runtime) openDataKey(ctx context.Context, it nodeseal.Item, keyID [32]byte) ([]byte, error) {
	node, err := r.dataKeyNode(nil)
	if err != nil {
		return nil, err
	}
	if plain, err := node.Open(it); err == nil {
		if dataKeyCheck(keyID)(plain) == nil {
			return plain, nil
		}
		clear(plain)
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, sfcp.ErrAdmission
	}
	v, err := r.dataKeyView(view)
	if err != nil {
		return nil, err
	}
	if !v.IsHolder(node.Self, it) {
		return nil, nodeseal.ErrNotHolder
	}
	node.View = v
	peers := map[[32]byte]nodeseal.Peer{}
	for _, peer := range r.voterPeers(v.members) {
		peers[[32]byte(peer.Key)] = dataKeyPeer{r: r, peer: peer}
	}
	if err = node.Pull(ctx, it, peers, dataKeyCheck(keyID)); err != nil {
		logsub.Changed(logsub.Engine, "data-key-missing", "a data key this voter should hold could not be fetched from another voter yet: %v", err)
		return nil, err
	}
	logsub.ClearChanged(logsub.Engine, "data-key-missing")
	return node.Open(it)
}

// dataKeyPeer is another voter over SFCP: it answers a pull with a box sealed to
// this node.
type dataKeyPeer struct {
	r    *Runtime
	peer sfcp.Peer
}

func (p dataKeyPeer) Offer(ctx context.Context, it nodeseal.Item) ([]byte, error) {
	body, err := json.Marshal(builtinValueRequest{Schema: 1, KeyPull: &dataKeyPull{Item: it}})
	if err != nil {
		return nil, err
	}
	call, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := p.r.callVaultValue(call, p.peer, body)
	if err != nil {
		return nil, err
	}
	reply, err := schema.Decode[builtinValueReply](raw)
	if err != nil || reply.Schema != 1 || len(reply.Box) == 0 {
		return nil, errors.New("no data key box")
	}
	return reply.Box, nil
}

// serveDataKeyPush keeps a data key a writing voter hands over before its
// record is committed. A key whose record exists is never replaced.
func (r *Runtime) serveDataKeyPush(ctx context.Context, caller [32]byte, p dataKeyPush) ([]byte, error) {
	if p.Item.Kind != credentialKeyKind && p.Item.Kind != providerKeyKind || p.Item.Revision != 1 || len(p.Item.ID) != 64 || len(p.Box) == 0 || len(p.Box) > 1024 || len(p.Payload) == 0 || len(p.Payload) > maxDataPayload || sha256.Sum256(p.Payload) != p.Digest {
		return nil, sfcp.ErrAdmission
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, sfcp.ErrAdmission
	}
	v, err := r.dataKeyView(view)
	if err != nil || !v.members.VoterKey(caller) || !v.members.VoterKey(r.Identity.Public) || v.Current(p.Item) {
		return nil, sfcp.ErrAdmission
	}
	node, err := r.dataKeyNode(&v)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	if err = node.Accept(caller, p.Item, p.Box, dataKeyCheck(p.KeyID)); err != nil {
		logsub.Changed(logsub.Engine, "data-key-refused", "a data key from %s was refused: %v", nodeseal.Fingerprint(caller), err)
		return nil, sfcp.ErrAdmission
	}
	if err = (nodeseal.BoltStore{DB: r.reports}).Put(payloadItem(p.Item, p.Digest), p.Payload); err != nil {
		return nil, sfcp.ErrAdmission
	}
	// Only this writer may later say that the write is over.
	if err = (nodeseal.BoltStore{DB: r.reports}).Put(writerItem(p.Item, p.Digest), caller[:]); err != nil {
		return nil, sfcp.ErrAdmission
	}
	return json.Marshal(builtinValueReply{Schema: 1})
}

// serveDataKeyPull answers a voter that asks for a data key: only a voter of
// this node's own committed view, only for a key a committed record names.
func (r *Runtime) serveDataKeyPull(ctx context.Context, caller [32]byte, p dataKeyPull) ([]byte, error) {
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, sfcp.ErrAdmission
	}
	v, err := r.dataKeyView(view)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	if p.Payload {
		// Only a voter of this node's committed view gets a payload, and only the
		// one a committed record names.
		digest, found := v.Digest(p.Item)
		if !found || !v.members.VoterKey(caller) || !v.members.VoterKey(r.Identity.Public) {
			return nil, sfcp.ErrAdmission
		}
		payload, ok := (nodeseal.BoltStore{DB: r.reports}).Get(payloadItem(p.Item, digest))
		if !ok || sha256.Sum256(payload) != digest {
			logsub.Changed(logsub.Engine, "data-payload-pull-refused", "a sealed payload requested by %s is not held here", nodeseal.Fingerprint(caller))
			return nil, sfcp.ErrAdmission
		}
		return json.Marshal(builtinValueReply{Schema: 1, Payload: payload})
	}
	node, err := r.dataKeyNode(&v)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	box, err := node.Offer(caller, p.Item)
	if err != nil {
		logsub.Changed(logsub.Engine, "data-key-pull-refused", "a data key request from %s was refused: %v", nodeseal.Fingerprint(caller), err)
		return nil, sfcp.ErrAdmission
	}
	return json.Marshal(builtinValueReply{Schema: 1, Box: box})
}

// dataPayload is the sealed payload that digest names for the data key item it:
// this node's own copy, or else one pulled from another voter and kept. The
// payload is ciphertext under the data key, but the digest is still checked.
func (r *Runtime) dataPayload(ctx context.Context, it nodeseal.Item, digest [32]byte) ([]byte, error) {
	store := nodeseal.BoltStore{DB: r.reports}
	pi := payloadItem(it, digest)
	if payload, ok := store.Get(pi); ok && sha256.Sum256(payload) == digest {
		return payload, nil
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, sfcp.ErrAdmission
	}
	v, err := r.dataKeyView(view)
	if err != nil {
		return nil, err
	}
	if cur, found := v.Digest(it); !found || cur != digest || r.Identity == nil || !v.members.VoterKey(r.Identity.Public) {
		return nil, nodeseal.ErrNotHolder
	}
	for _, peer := range r.voterPeers(v.members) {
		body, err := json.Marshal(builtinValueRequest{Schema: 1, KeyPull: &dataKeyPull{Item: it, Payload: true}})
		if err != nil {
			return nil, err
		}
		call, cancel := context.WithTimeout(ctx, 10*time.Second)
		raw, err := r.callVaultValue(call, peer, body)
		cancel()
		if err != nil {
			continue
		}
		reply, err := schema.Decode[builtinValueReply](raw)
		if err != nil || reply.Schema != 1 || len(reply.Payload) == 0 || len(reply.Payload) > maxDataPayload || sha256.Sum256(reply.Payload) != digest {
			continue
		}
		if err = store.Put(pi, reply.Payload); err != nil {
			return nil, err
		}
		logsub.ClearChanged(logsub.Engine, "data-payload-missing")
		return reply.Payload, nil
	}
	logsub.Changed(logsub.Engine, "data-payload-missing", "a sealed payload this voter should hold could not be fetched from another voter yet")
	return nil, nodeseal.ErrIncomplete
}
