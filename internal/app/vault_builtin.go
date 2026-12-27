// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/userauth"
)

// builtinValueRequest is the VaultValue body: a writing voter asking another
// current voter to store a sealed value of a Dispatched builtin write.
// Fetch instead asks a holder for the sealed value of a published revision,
// so a voter that lacks it can fill it in.
type builtinValueRequest struct {
	Schema    uint8
	Replicate *secrets.BuiltinValue `json:",omitempty"`
	Fetch     *builtinFetch         `json:",omitempty"`
	// Box is the data key of Replicate sealed to the receiving voter.
	Box []byte `json:",omitempty"`
	// KeyPush and KeyPull move the data key of a credential record or a
	// provider account between voters (data_keys.go).
	KeyPush *dataKeyPush `json:",omitempty"`
	KeyPull *dataKeyPull `json:",omitempty"`
	// HolderAsk collects a voter's holder receipts for a removal.
	HolderAsk *holderAsk `json:",omitempty"`
	// Discard tells a voter that a hand-over's write is over.
	Discard *dataDiscard `json:",omitempty"`
}
type builtinFetch struct {
	Realm  string
	Digest [32]byte
}

// builtinValueReply is a holder's signed statement for the stored value,
// or for a fetch the sealed value itself.
type builtinValueReply struct {
	Schema uint8
	Holder secrets.HolderReceipt
	Value  *secrets.BuiltinValue `json:",omitempty"`
	// Box is the data key of Value sealed to the voter that fetched it.
	Box []byte `json:",omitempty"`
	// Payload is a sealed credential or provider payload (ciphertext).
	Payload []byte `json:",omitempty"`
	// Receipts answer a HolderAsk.
	Receipts []nodeseal.HolderReceipt `json:",omitempty"`
}

// builtinWrite seals, stores and replicates one builtin write on this voter
// and reports it Applied once a majority of the current voters hold it.
// Without a majority it stays Unknown: recover continues with the same
// sealed value and never takes new input.
func (r *Runtime) builtinWrite(ctx context.Context, permit control.VaultWritePermit, q userauth.SecretRequest) (secrets.WriteObservation, error) {
	w := permit.Record
	self := r.commandIdentity()
	fact := secrets.WriteObservation{Cluster: permit.Cluster, Tenant: q.Realm, Request: w.Request, Generation: w.Generation, ExpectedObjectRevision: w.ExpectedObjectRevision, Writer: w.Writer, Operation: w.Journal.LastID, Outcome: reconcile.EffectUnknown, Reporter: self.Public}
	sign := func(err error) (secrets.WriteObservation, error) {
		fact.Signature = ed25519.Sign(self.Private, secrets.WriteObservationBytes(fact))
		return fact, err
	}
	if w.Observation != nil && w.Observation.Outcome == reconcile.EffectApplied {
		// Already settled in Raft: the committed fact is the answer.
		return *w.Observation, nil
	}
	if r.vault.builtin == nil {
		return sign(secrets.ErrProvider)
	}
	writeKey := secrets.BuiltinWriteKey(permit.Cluster, q.Realm, w)
	v, err := r.vault.builtin.ForWrite(writeKey)
	switch {
	case err == nil:
		if !v.Binds(permit.Cluster, q.Realm, w) || v.Sealer != self.Public {
			logsub.Infof(logsub.Vault, "vault write %s/%s: the local builtin value does not match this write", q.Realm, q.ID)
			return sign(secrets.ErrProvider)
		}
	case !errors.Is(err, storage.ErrMissing):
		logsub.Warnf(logsub.Vault, "vault write %s/%s: builtin store: %v", q.Realm, q.ID, err)
		return sign(secrets.ErrProvider)
	case q.Mode == "recover" || w.Status() != "Dispatched":
		// Nothing was sealed here; whoever sealed it must continue.
		logsub.Infof(logsub.Vault, "vault write %s/%s: no local builtin value to recover", q.Realm, q.ID)
		return sign(secrets.ErrProvider)
	default:
		values := q.Values
		if q.Adopt != nil {
			opened, ok := r.openAdoptedSecret(ctx, q, w.Request.Object, w.Request.ID)
			if !ok {
				// Refused before anything was stored: the write did not happen.
				fact.Outcome = reconcile.EffectNotApplied
				return sign(secrets.ErrProvider)
			}
			defer func() {
				for _, v := range opened {
					clear(v)
				}
			}()
			values = opened
		}
		if w.Request.Kind == secrets.VerifierWrite && w.Request.Protected {
			if _, err := identity.RestorePasswordVerifier(values["verifier"]); err != nil {
				logsub.Infof(logsub.Vault, "vault write %s/%s: bad password verifier input", q.Realm, q.ID)
				return sign(secrets.ErrProvider)
			}
		}
		key, err := secrets.NewBuiltinKey()
		if err != nil {
			return sign(secrets.ErrProvider)
		}
		v, err = secrets.SealBuiltinValue(key, permit.Cluster, q.Realm, w, self.Public, values)
		if err != nil {
			clear(key)
			logsub.Infof(logsub.Vault, "vault write %s/%s: the values do not fit this write (keys or size)", q.Realm, q.ID)
			// Refused before anything was stored: the write did not happen.
			fact.Outcome = reconcile.EffectNotApplied
			return sign(secrets.ErrProvider)
		}
		// The data key is kept only in this voter's own box, stored with the
		// value in one write.
		node, box, err := r.vaultKeyNode(nil)
		if err == nil {
			err = node.Put(vaultKeyItem(v.Digest()), key)
		}
		clear(key)
		if err != nil {
			logsub.Warnf(logsub.Vault, "vault write %s/%s: cannot seal the data key to this node", q.Realm, q.ID)
			return sign(secrets.ErrProvider)
		}
		if err = r.vault.builtin.PutWithBox(writeKey, v, *box); err != nil {
			logsub.Warnf(logsub.Vault, "vault write %s/%s: builtin store: %v", q.Realm, q.ID, err)
			return sign(secrets.ErrProvider)
		}
	}
	holders, err := r.replicateBuiltin(ctx, v)
	if err != nil {
		logsub.Warnf(logsub.Vault, "vault write %s/%s: builtin value held by %d voters, not a majority yet: %v", q.Realm, q.ID, len(holders), err)
		return sign(secrets.ErrProvider)
	}
	fact.Outcome = reconcile.EffectApplied
	receipt := secrets.BuiltinReceipt(v)
	fact.ProviderRevision = receipt.Revision
	fact.Digest = v.Digest()
	fact.Holders = holders
	if w.Request.Kind == secrets.VerifierWrite && w.Request.Protected {
		if fact.VerifierRef, err = receipt.VerifierReference(); err != nil {
			fact = secrets.WriteObservation{Cluster: fact.Cluster, Tenant: fact.Tenant, Request: fact.Request, Generation: fact.Generation, ExpectedObjectRevision: fact.ExpectedObjectRevision, Writer: fact.Writer, Operation: fact.Operation, Outcome: reconcile.EffectUnknown, Reporter: fact.Reporter}
			return sign(secrets.ErrProvider)
		}
	}
	return sign(nil)
}

// replicateBuiltin collects holder receipts for v: this voter's own and those
// of the other current voters that store it. It returns them sorted, and an
// error unless they are a majority of the current voters.
func (r *Runtime) replicateBuiltin(ctx context.Context, v secrets.BuiltinValue) ([]secrets.HolderReceipt, error) {
	self := r.commandIdentity()
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, sfcp.ErrAdmission
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(self.Public) {
		return nil, sfcp.ErrAdmission
	}
	voters := members.SessionIssuers()
	holders := []secrets.HolderReceipt{{Voter: self.Public, Signature: ed25519.Sign(self.Private, v.HolderBytes(self.Public))}}
	keys, err := r.vaultKeyView(view)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	node, _, err := r.vaultKeyNode(&keys)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	key, err := r.openBuiltinKey(v)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	defer clear(key)
	for _, peer := range r.voterPeers(members) {
		if len(holders)*2 > len(voters) {
			break
		}
		voter := [32]byte(peer.Key)
		// Each voter gets the data key in a box sealed to its own published
		// seal key; one without a key yet is skipped (it fills in later).
		box, err := node.Send(voter, vaultKeyItem(v.Digest()), key)
		if err != nil {
			continue
		}
		body, err := json.Marshal(builtinValueRequest{Schema: 1, Replicate: &v, Box: box})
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
		if err != nil || reply.Schema != 1 || reply.Holder.Voter != voter || !ed25519.Verify(ed25519.PublicKey(voter[:]), v.HolderBytes(voter), reply.Holder.Signature) {
			continue
		}
		holders = append(holders, reply.Holder)
	}
	slices.SortFunc(holders, func(a, b secrets.HolderReceipt) int { return slices.Compare(a.Voter[:], b.Voter[:]) })
	if len(holders)*2 <= len(voters) {
		return holders, sfcp.ErrAdmission
	}
	return holders, nil
}

// voterPeers lists the other current voters reachable as members, by ID.
func (r *Runtime) voterPeers(members membership.Directory) []sfcp.Peer {
	peers := []sfcp.Peer{}
	for _, entry := range members.Entries {
		key, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil || key == r.commandIdentity().Public || !members.VoterKey(key) {
			continue
		}
		if peer, ok := r.Mesh.Peer(sfcp.Identity(key)); ok && peer.Member {
			peers = append(peers, peer)
		}
	}
	slices.SortFunc(peers, func(a, b sfcp.Peer) int { return strings.Compare(a.ID, b.ID) })
	return peers
}

func (r *Runtime) callVaultValue(ctx context.Context, peer sfcp.Peer, body []byte) ([]byte, error) {
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return nil, err
	}
	return session.CallVaultValue(ctx, body)
}

// serveVaultValue stores a sealed value for a writing voter. Both ends must
// be current voters and the write Dispatched (or Unknown) with the same
// public receipt. The value is never opened here.
func (r *Runtime) serveVaultValue() error {
	return r.Mesh.OnVaultValue(func(ctx context.Context, s *sfcp.Session, body []byte) ([]byte, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(r.ctx, cancel)
		defer stop()
		q, err := schema.Decode[builtinValueRequest](body)
		if err != nil || q.Schema != 1 {
			return nil, sfcp.ErrAdmission
		}
		if q.Discard != nil {
			if q.Replicate != nil || q.Fetch != nil || q.KeyPush != nil || q.KeyPull != nil || q.HolderAsk != nil {
				return nil, sfcp.ErrAdmission
			}
			r.life.RLock()
			defer r.life.RUnlock()
			if r.closed || r.reports == nil {
				return nil, sfcp.ErrAdmission
			}
			return r.serveDataDiscard(ctx, [32]byte(s.Peer().Key), *q.Discard)
		}
		if q.HolderAsk != nil {
			if q.Replicate != nil || q.Fetch != nil || q.KeyPush != nil || q.KeyPull != nil {
				return nil, sfcp.ErrAdmission
			}
			r.life.RLock()
			defer r.life.RUnlock()
			if r.closed || r.reports == nil {
				return nil, sfcp.ErrAdmission
			}
			return r.serveHolderAsk(ctx, [32]byte(s.Peer().Key), *q.HolderAsk)
		}
		if q.KeyPush != nil || q.KeyPull != nil {
			if q.Replicate != nil || q.Fetch != nil || (q.KeyPush == nil) == (q.KeyPull == nil) {
				return nil, sfcp.ErrAdmission
			}
			r.life.RLock()
			defer r.life.RUnlock()
			if r.closed || r.reports == nil {
				return nil, sfcp.ErrAdmission
			}
			if q.KeyPush != nil {
				return r.serveDataKeyPush(ctx, [32]byte(s.Peer().Key), *q.KeyPush)
			}
			return r.serveDataKeyPull(ctx, [32]byte(s.Peer().Key), *q.KeyPull)
		}
		if (q.Replicate == nil) == (q.Fetch == nil) {
			return nil, sfcp.ErrAdmission
		}
		if q.Fetch != nil {
			return r.serveBuiltinFetch(ctx, [32]byte(s.Peer().Key), *q.Fetch)
		}
		v := *q.Replicate
		caller := [32]byte(s.Peer().Key)
		self := r.commandIdentity()
		r.life.RLock()
		defer r.life.RUnlock()
		if r.closed || r.reports == nil || r.vault.builtin == nil || v.Sealer != caller {
			return nil, sfcp.ErrAdmission
		}
		view, err := r.physicalOwners()[0].currentView(ctx)
		if err != nil || view.Local {
			return nil, sfcp.ErrAdmission
		}
		members, err := r.controlPolicy.Members(view.State)
		if err != nil || !members.VoterKey(caller) || !members.VoterKey(self.Public) {
			return nil, sfcp.ErrAdmission
		}
		vault, err := r.controlPolicy.Vault(view.State)
		if err != nil {
			return nil, sfcp.ErrAdmission
		}
		tree, ok := vault.Trees[v.Realm]
		if !ok {
			return nil, sfcp.ErrAdmission
		}
		w, ok := tree.Write(v.Write)
		if !ok || w.Status() != "Dispatched" && w.Status() != "Unknown" || !v.Binds(r.controlPolicy.Cluster, v.Realm, w) {
			return nil, sfcp.ErrAdmission
		}
		keys, err := r.vaultKeyView(view)
		if err != nil {
			return nil, sfcp.ErrAdmission
		}
		node, box, err := r.vaultKeyNode(&keys)
		if err == nil {
			err = node.Accept(caller, vaultKeyItem(v.Digest()), q.Box, builtinKeyCheck(v))
		}
		if err != nil {
			logsub.Changed(logsub.Vault, "vault-value-box-refused", "a vault value from %s was refused: its data key box does not open here", nodeseal.Fingerprint(caller))
			return nil, sfcp.ErrAdmission
		}
		if err = r.vault.builtin.PutWithBox(secrets.BuiltinWriteKey(r.controlPolicy.Cluster, v.Realm, w), v, *box); err != nil {
			logsub.Warnf(logsub.Vault, "vault value %s/%s: refused to hold: %v", v.Realm, v.Write, err)
			return nil, sfcp.ErrAdmission
		}
		return json.Marshal(builtinValueReply{Schema: 1, Holder: secrets.HolderReceipt{Voter: self.Public, Signature: ed25519.Sign(self.Private, v.HolderBytes(self.Public))}})
	})
}

// openBuiltinLeaf opens the published builtin revision of permit from this
// voter's local store. The caller holds r.life and clears the values.
func (r *Runtime) openBuiltinLeaf(permit control.AppInputFetchPermit) (secrets.Fetched, error) {
	h := permit.Builtin
	if h == nil || r.vault.builtin == nil || h.Kind != secrets.ValueWrite || h.Object != permit.Leaf.Reference.Object || h.Revision != permit.Leaf.Reference.Revision {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	v, err := r.vault.builtin.Get(h.Digest)
	if err != nil || v.Cluster != r.controlPolicy.Cluster || v.Realm != permit.Realm || v.Kind != secrets.ValueWrite || v.Object != h.Object || v.Revision != h.Revision || !slices.Equal(v.Keys, permit.Leaf.Reference.Keys) {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	key, err := r.openBuiltinKey(v)
	if err != nil {
		return secrets.Fetched{}, r.unreadableBuiltin(v)
	}
	defer clear(key)
	values, err := secrets.OpenBuiltinValue(key, v)
	if err != nil {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	return secrets.Fetched{Secret: permit.Leaf.Secret, Reference: permit.Leaf.Reference, Values: values}, nil
}

// fetchBuiltinLeaf reads a builtin leaf here when this node is a voter that
// holds it, else from the other current voters. Every voter
// asked checks its own permit for this consumer again.
func (r *Runtime) fetchBuiltinLeaf(ctx context.Context, q control.AppInputFetch) (secrets.Fetched, error) {
	_, members, err := r.members(ctx, false)
	if err != nil {
		return secrets.Fetched{}, err
	}
	self := r.commandIdentity().Public
	var failures []error
	if members.VoterKey(self) {
		value, err := r.readAppInputLeaf(ctx, q)
		if err == nil {
			return value, nil
		}
		failures = append(failures, fmt.Errorf("local: %w", err))
	}
	// Every current voter holds every published revision, a pinned older
	// one too, so any of them may answer.
	peers := r.voterPeers(members)
	for _, peer := range peers {
		call, cancel := context.WithTimeout(ctx, 10*time.Second)
		value, err := r.fetchAppInputFrom(call, q, peer)
		cancel()
		if err == nil {
			return value, nil
		}
		// Keep every voter's answer: the last one alone (often a voter that
		// never held this revision) hides why the others refused.
		failures = append(failures, fmt.Errorf("voter %x: %w", peer.Key[:4], err))
	}
	if len(failures) == 0 {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	return secrets.Fetched{}, errors.Join(failures...)
}

// openBuiltinVerifier opens a group's builtin password verifier from this
// voter's local store, by the digest Raft holds for binding.
func (r *Runtime) openBuiltinVerifier(ctx context.Context, realm string, binding secrets.VerifierBinding) (secrets.Fetched, error) {
	if r.vault.builtin == nil {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	vault, err := r.controlPolicy.Vault(view.State)
	if err != nil {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	h, ok := vault.Trees[realm].BuiltinHolding(secrets.VerifierWrite, binding.Reference.Object, binding.Reference.Revision)
	if !ok {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	v, err := r.vault.builtin.Get(h.Digest)
	if err != nil || v.Cluster != r.controlPolicy.Cluster || v.Realm != realm || v.Kind != secrets.VerifierWrite || v.Object != h.Object || v.Revision != h.Revision || v.Receipt != binding.Receipt {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	key, err := r.openBuiltinKey(v)
	if err != nil {
		return secrets.Fetched{}, r.unreadableBuiltin(v)
	}
	defer clear(key)
	values, err := secrets.OpenBuiltinValue(key, v)
	if err != nil {
		return secrets.Fetched{}, secrets.ErrProvider
	}
	return secrets.Fetched{Reference: binding.Reference, Values: values}, nil
}

// unreadableBuiltin is the answer when the data key of v could not be opened:
// secrets.ErrLost when a force removal accepted losing it, else the plain
// provider failure. It looks at the mark only after opening failed, so a holder
// that comes back from a backup still opens the value.
func (r *Runtime) unreadableBuiltin(v secrets.BuiltinValue) error {
	ctx, cancel := context.WithTimeout(r.ctx, 2*time.Second)
	defer cancel()
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return secrets.ErrProvider
	}
	if r.controlPolicy.LostSecret(view.State, control.HolderVault, control.VaultHolderID(v.Realm, v.Kind, v.Object, v.Revision), v.Digest()) {
		// The caller answers as for any provider failure; the reason is only here.
		logsub.Changed(logsub.Engine, "vault-value-lost/"+v.Realm+"/"+v.Object, "vault value %s/%s revision %d was lost when a node was removed; set it again (sfcli node lost lists the lost secrets)", v.Realm, v.Object, v.Revision)
		return secrets.ErrLost
	}
	return secrets.ErrProvider
}
