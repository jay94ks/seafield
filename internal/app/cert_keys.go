// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/certstore"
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

// Certificate data keys are per-node sealed items (devel
// next-version/per-node-sealing.md). The key K that seals one certificate's
// private key is random, drawn by the node that uploads it; there is no master
// to derive it from. K lives only as boxes sealed to the seal key of each node
// that holds it: every voter, and an ingress node whose committed placement
// opens TLS for a host the certificate covers
// (control.Policy.CertificateKeyHolder). A node that needs K and has no box asks
// any holder; the holder checks the requester against its own committed view
// and answers with K sealed to the requester's published seal key.

const certKeyKind = "cert-key"

// certKeyItem names the data key of the certificate with fingerprint id. A
// certificate's key never changes, so its revision is 1.
func certKeyItem(id certstore.ID) nodeseal.Item {
	return nodeseal.Item{Kind: certKeyKind, ID: hex.EncodeToString(id[:]), Revision: 1}
}

// certKeyView is a node's committed view of who holds which certificate key. A
// fingerprint is tied to a record through the live body this node holds.
type certKeyView struct {
	policy  control.Policy
	state   state.State
	members membership.Directory
	book    certstore.RecordBook
	store   certstore.LiveStore
	domain  bool
}

func (r *Runtime) certKeyView(view cluster.View) (certKeyView, error) {
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return certKeyView{}, err
	}
	book, err := r.controlPolicy.CertRecords(view.State)
	if err != nil {
		return certKeyView{}, err
	}
	return certKeyView{policy: r.controlPolicy, state: view.State, members: members, book: book, store: r.certLive(), domain: r.Engine().ClusterFeatures().Has(buildinfo.MemberIngressDomainCertV1)}, nil
}

// record is the committed record whose body, held here, carries the
// fingerprint of it.
func (v certKeyView) record(it nodeseal.Item) (certstore.CertRecord, bool) {
	rec, _, ok := v.recordBody(it)
	return rec, ok
}

func (v certKeyView) recordBody(it nodeseal.Item) (certstore.CertRecord, certstore.CertBody, bool) {
	if it.Kind != certKeyKind || it.Revision != 1 {
		return certstore.CertRecord{}, certstore.CertBody{}, false
	}
	for _, rec := range v.book.Records {
		b, err := v.store.Get(rec.ID)
		if err == nil && hex.EncodeToString(b.Certificate.Metadata.ID[:]) == it.ID {
			return rec, b, true
		}
	}
	return certstore.CertRecord{}, certstore.CertBody{}, false
}

func (v certKeyView) SealKey(node [32]byte) ([32]byte, bool) {
	return v.policy.NodeSealKey(v.state, node)
}

func (v certKeyView) Current(it nodeseal.Item) bool {
	_, ok := v.record(it)
	return ok
}

func (v certKeyView) IsHolder(node [32]byte, it nodeseal.Item) bool {
	rec, ok := v.record(it)
	return ok && v.policy.CertificateKeyHolder(v.state, node, rec, v.domain)
}

func (v certKeyView) Held(node [32]byte) []nodeseal.Item {
	var out []nodeseal.Item
	for _, rec := range v.book.Records {
		b, err := v.store.Get(rec.ID)
		if err == nil && v.policy.CertificateKeyHolder(v.state, node, rec, v.domain) {
			out = append(out, certKeyItem(b.Certificate.Metadata.ID))
		}
	}
	return out
}

// certKeyOwnNode is this node's sealing state without a committed view: enough to
// open and keep its own boxes (backup and restore).
func (r *Runtime) certKeyOwnNode() (*nodeseal.Node, error) {
	key, err := nodeseal.NewKey(r.Identity.Private.Seed())
	if err != nil {
		return nil, err
	}
	return &nodeseal.Node{Self: r.Identity.Public, Key: key, Store: nodeseal.BoltStore{DB: r.reports}}, nil
}

// certKeyNode is this node's sealing state over the committed view.
func (r *Runtime) certKeyNode(view cluster.View) (*nodeseal.Node, certKeyView, error) {
	v, err := r.certKeyView(view)
	if err != nil {
		return nil, v, err
	}
	key, err := nodeseal.NewKey(r.Identity.Private.Seed())
	if err != nil {
		return nil, v, err
	}
	return &nodeseal.Node{Self: r.Identity.Public, Key: key, Store: nodeseal.BoltStore{DB: r.reports}, View: v}, v, nil
}

// certKeyVerify is the kind's check on a key before it is kept: it must be the
// key the certificate names.
func certKeyVerify(keyID [32]byte) func([]byte) error {
	return func(plain []byte) error {
		sum := sha256.Sum256(plain)
		if len(plain) != 32 || subtle.ConstantTimeCompare(sum[:], keyID[:]) != 1 {
			return nodeseal.ErrRejected
		}
		return nil
	}
}

// certKeyPull asks a holder for the key of an item; certKeyPush hands a voter
// the key of an upload that is not committed yet; certKeyBox is the answer to a
// pull (a box sealed to the asker, never the key in the clear).
type certKeyPull struct {
	Schema  uint8
	Cluster [32]byte
	Item    nodeseal.Item
}
type certKeyPush struct {
	Schema  uint8
	Cluster [32]byte
	Item    nodeseal.Item
	KeyID   [32]byte
	Box     []byte
	// Possession is the sender's proof that it holds the certificate's private
	// key (the same signed request that proved it to a voter before): only the
	// uploader can hand over the key of a certificate that has no record yet, so
	// nobody can squat a fingerprint it has only seen in public.
	Possession certstore.SealRequest
}
type certKeyBox struct {
	Schema uint8
	Box    []byte
}

// serveCertificateKeys answers a key pull or accepts a key push. The caller is
// the SFCP-authenticated peer. Every refusal is the fixed admission refusal;
// the reason is logged once per change, with fingerprints only.
func (r *Runtime) serveCertificateKeys(view cluster.View, caller [32]byte, q certificateRequest) ([]byte, error) {
	node, v, err := r.certKeyNode(view)
	if err != nil || !v.members.MemberKey(caller) {
		return nil, sfcp.ErrAdmission
	}
	refuse := func(why error) ([]byte, error) {
		logsub.Changed(logsub.Engine, "cert-key-refused", "a certificate key request from %s was refused: %v", nodeseal.Fingerprint(caller), why)
		return nil, sfcp.ErrAdmission
	}
	if q.KeyPull != nil {
		p := q.KeyPull
		if p.Schema != 1 || p.Cluster != r.controlPolicy.Cluster || p.Item.Kind != certKeyKind {
			return refuse(errors.New("not a certificate key request"))
		}
		box, err := node.Offer(caller, p.Item)
		if err != nil {
			return refuse(err)
		}
		return json.Marshal(certKeyBox{Schema: 1, Box: box})
	}
	p := q.KeyPush
	if p.Schema != 1 || p.Cluster != r.controlPolicy.Cluster || p.Item.Kind != certKeyKind || p.Item.Revision != 1 {
		return refuse(errors.New("not a certificate key hand-over"))
	}
	// Only a voter takes a key before its record is committed, and only from a
	// full member; other holders pull once the record exists.
	if !v.members.VoterKey(node.Self) || !v.members.WorkKey(caller) {
		return refuse(nodeseal.ErrNotHolder)
	}
	if err := certKeyPossession(*p, caller, r.controlPolicy.Cluster, time.Now().Unix()); err != nil {
		return refuse(err)
	}
	if err := acceptCertKeyPush(node, caller, *p); err != nil {
		return refuse(err)
	}
	return json.Marshal(certPushReply{Schema: 1, Applied: true})
}

// Offer makes a session the nodeseal peer of that node: a pull over SFCP.
func (p sessionCertPeer) Offer(ctx context.Context, it nodeseal.Item) ([]byte, error) {
	raw, err := p.ask(ctx, certificateRequest{KeyPull: &certKeyPull{Schema: 1, Cluster: p.r.controlPolicy.Cluster, Item: it}})
	if err != nil {
		return nil, err
	}
	reply, err := schema.Decode[certKeyBox](raw)
	if err != nil || reply.Schema != 1 || len(reply.Box) == 0 {
		return nil, nodeseal.ErrRejected
	}
	return reply.Box, nil
}

func (p sessionCertPeer) pushKey(ctx context.Context, it nodeseal.Item, keyID [32]byte, box []byte, possession certstore.SealRequest) (bool, error) {
	raw, err := p.ask(ctx, certificateRequest{KeyPush: &certKeyPush{Schema: 1, Cluster: p.r.controlPolicy.Cluster, Item: it, KeyID: keyID, Box: box, Possession: possession}})
	if err != nil {
		return false, err
	}
	reply, err := schema.Decode[certPushReply](raw)
	if err != nil || reply.Schema != 1 {
		return false, fmt.Errorf("the reply is not understood")
	}
	return reply.Applied, nil
}

// certKeyPeers are the other members this node can reach, by identity key.
func (r *Runtime) certKeyPeers(members membership.Directory, votersOnly bool) map[[32]byte]sessionCertPeer {
	out := map[[32]byte]sessionCertPeer{}
	for _, entry := range members.Entries {
		key, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil || key == r.Identity.Public || votersOnly && !members.VoterKey(key) {
			continue
		}
		if peer, ok := r.Mesh.Peer(sfcp.Identity(key)); ok && peer.Member {
			out[key] = sessionCertPeer{r: r, peer: peer}
		}
	}
	return out
}

// errCertKeyPending says the key is not in this node's own box and the caller
// asked not to wait for another node.
var errCertKeyPending = errors.New("the certificate key is not held here yet")

// openCertKey is the key of the certificate with fingerprint id: opened from
// this node's own box, or else pulled from a holder (any holder answers a
// requester its own committed view lists) and kept. With local set it never
// asks another node. The caller clears it.
func (r *Runtime) openCertKey(ctx context.Context, view cluster.View, id certstore.ID, keyID [32]byte, local bool) ([]byte, error) {
	node, v, err := r.certKeyNode(view)
	if err != nil {
		return nil, err
	}
	it := certKeyItem(id)
	if plain, err := node.Open(it); err == nil {
		if certKeyVerify(keyID)(plain) == nil {
			return plain, nil
		}
		clear(plain)
	}
	if r.keyFromRetainedOwner(node, it, keyID) {
		return node.Open(it)
	}
	if local {
		return nil, errCertKeyPending
	}
	if !v.IsHolder(node.Self, it) {
		return nil, nodeseal.ErrNotHolder
	}
	peers := map[[32]byte]nodeseal.Peer{}
	for k, p := range r.certKeyPeers(v.members, false) {
		peers[k] = p
	}
	if err := node.Pull(ctx, it, peers, certKeyVerify(keyID)); err != nil {
		return nil, err
	}
	return node.Open(it)
}

// uploadCertKey is the data key of a new upload of the certificate with
// fingerprint id. This node draws it at random, or reuses the one it drew for an
// earlier try of the same upload (a copy stays in its own box until the record
// is committed), proves it holds the certificate's private key, and hands the key
// to the voters before the record is committed. The caller clears it.
func (r *Runtime) uploadCertKey(ctx context.Context, view cluster.View, id certstore.ID, material certstore.Material, at int64) ([]byte, error) {
	pair, err := tls.X509KeyPair(material.Chain, material.Key)
	if err != nil || len(pair.Certificate) == 0 {
		return nil, certstore.ErrCertificate
	}
	signer, ok := pair.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, certstore.ErrCertificate
	}
	possession, err := certstore.SignSealRequest(certstore.SealRequest{Schema: 1, Cluster: r.controlPolicy.Cluster, Member: r.Identity.Public, ID: id, Leaf: pair.Certificate[0], At: at}, signer)
	if err != nil {
		return nil, err
	}
	node, _, err := r.certKeyNode(view)
	if err != nil {
		return nil, err
	}
	it := certKeyItem(id)
	key, err := node.Open(it)
	if err != nil {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		// Kept in this node's own box so a retry of the upload sends the same key.
		if err := node.Put(it, key); err != nil {
			clear(key)
			return nil, err
		}
	}
	if err := r.distributeCertKey(ctx, view, id, key, possession); err != nil {
		clear(key)
		return nil, err
	}
	return key, nil
}

// distributeCertKey hands the new key of an upload to the voters before the
// record is committed: this node keeps a copy only when it is a voter itself,
// and the upload goes on only when at least the floor of the voters hold a box.
// A voter that published no seal key is skipped and logged once per change.
func (r *Runtime) distributeCertKey(ctx context.Context, view cluster.View, id certstore.ID, key []byte, possession certstore.SealRequest) error {
	node, v, err := r.certKeyNode(view)
	if err != nil {
		return err
	}
	it := certKeyItem(id)
	keyID := sha256.Sum256(key)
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
		logsub.Changed(logsub.Engine, "cert-key-no-seal", "%d voter(s) have no seal key published and hold no certificate key yet", len(skipped))
	} else {
		logsub.ClearChanged(logsub.Engine, "cert-key-no-seal")
	}
	need := nodeseal.Floor(len(voters))
	acks := 0
	peers := r.certKeyPeers(v.members, true)
	for _, h := range holders {
		if h == node.Self {
			if err := node.Put(it, key); err != nil {
				return err
			}
			acks++
			continue
		}
		p, ok := peers[h]
		if !ok {
			continue
		}
		box, err := node.Send(h, it, key)
		if err != nil {
			continue
		}
		pushCtx, cancel := context.WithTimeout(ctx, certificateVoterWait)
		applied, err := p.pushKey(pushCtx, it, keyID, box, possession)
		cancel()
		if err == nil && applied {
			acks++
		}
	}
	if acks < need || acks == 0 {
		return fmt.Errorf("certificate key: %d of %d voters hold it: %w", acks, need, nodeseal.ErrIncomplete)
	}
	return nil
}

// certKeyPossession checks that a hand-over comes with the certificate's own
// proof: signed by its private key, naming this item and the sending member,
// and fresh.
func certKeyPossession(p certKeyPush, caller, cluster [32]byte, now int64) error {
	id, ok := certstore.ParseID(p.Item.ID)
	if !ok || certKeyItem(id) != p.Item || p.Possession.ID != id || p.Possession.Member != caller || !access.Recent(p.Possession.At, now, 60) || p.Possession.Verify(cluster) != nil {
		return errors.New("the hand-over does not prove the certificate's private key")
	}
	return nil
}

// acceptCertKeyPush keeps the key of an upload handed over before its record is
// committed. A hand-over is only for such an upload: for a committed item the
// holders already have the key (or pull it from one), so a push there could
// only replace it. A box this node already holds and can open is never
// replaced either: the same key (by the id the sender names) is acknowledged
// again, another one is refused, so a member cannot swap a held key for one of
// its own choosing. Every refusal says why in fixed words.
func acceptCertKeyPush(node *nodeseal.Node, caller [32]byte, p certKeyPush) error {
	if node.View.Current(p.Item) {
		return errors.New("the certificate key is already committed")
	}
	if held, err := node.Open(p.Item); err == nil {
		same := certKeyVerify(p.KeyID)(held) == nil
		clear(held)
		if !same {
			return errors.New("a different certificate key is already held")
		}
		return nil
	}
	return node.Accept(caller, p.Item, p.Box, certKeyVerify(p.KeyID))
}

// keyFromRetainedOwner re-seals a key to this node's current seal key from a box
// that only an earlier identity of this node can open (the identity was rotated,
// so the seal key changed): the retained owner keeps the old seed until nothing
// is sealed to it. It reports whether the current node now holds the key.
func (r *Runtime) keyFromRetainedOwner(node *nodeseal.Node, it nodeseal.Item, keyID [32]byte) bool {
	for _, owner := range r.physicalOwners() {
		if owner == r || owner.reports == nil || owner.Identity == nil {
			continue
		}
		old, err := owner.certKeyOwnNode()
		if err != nil {
			continue
		}
		plain, err := old.Open(it)
		if err != nil {
			continue
		}
		ok := certKeyVerify(keyID)(plain) == nil && node.Put(it, plain) == nil
		clear(plain)
		if ok {
			return true
		}
	}
	return false
}

// reconcileCertKeys makes sure this node holds a box for every certificate it is
// a holder of (a new voter, a newly placed gateway, a node whose seal key
// changed): a missing or unopenable box is replaced by the key a current holder
// seals to this node. A key nobody can give yet is logged once per change and
// asked for again on the next pass.
func (r *Runtime) reconcileCertKeys(ctx context.Context, view cluster.View) error {
	if view.Local || r.historicalOwner || r.reports == nil || r.Identity == nil {
		return nil
	}
	node, v, err := r.certKeyNode(view)
	if err != nil {
		return err
	}
	peers := map[[32]byte]nodeseal.Peer{}
	for k, p := range r.certKeyPeers(v.members, false) {
		peers[k] = p
	}
	var missing int
	for _, it := range v.Held(node.Self) {
		_, body, ok := v.recordBody(it)
		if !ok {
			continue
		}
		keyID := body.Certificate.KeyID
		if plain, err := node.Open(it); err == nil {
			clear(plain)
			continue
		}
		if r.keyFromRetainedOwner(node, it, keyID) {
			continue
		}
		if err := node.Pull(ctx, it, peers, certKeyVerify(keyID)); err != nil {
			missing++
		}
	}
	if missing > 0 {
		logsub.Changed(logsub.Engine, "cert-key-missing", "%d certificate key(s) this node should hold could not be fetched from a holder yet", missing)
		return fmt.Errorf("certificate keys: %d not held yet", missing)
	}
	logsub.ClearChanged(logsub.Engine, "cert-key-missing")
	return nil
}
