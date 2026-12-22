// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// The bodies of certificates are live data: Raft only says which records
// exist. A node that lacks a body, or holds an older version, pulls the newer
// one from a node that has it; the node that made or renewed a body pushes it
// to the voters so they can answer. A body is verified against the committed
// record and a signer the committed view trusts before it is kept, so a peer
// cannot hand over a forged or stale one. Nothing here writes Raft.

// certReplyBytes bounds the bodies of one pull reply (the purpose carries at
// most 64 KiB of payload).
const certReplyBytes = 48 << 10

type certHave struct {
	ID      certstore.CertID
	Version uint64
}

// certBodyRequest asks for every body newer than the versions listed (a
// missing id is version 0).
type certBodyRequest struct {
	Schema  uint8
	Cluster [32]byte
	Have    []certHave
}

// certBodyReply carries bodies; More says the reply was cut at the size
// bound and the asker should ask again with what it now has.
type certBodyReply struct {
	Schema uint8
	Bodies []certstore.CertBody `json:",omitempty"`
	More   bool                 `json:",omitempty"`
}

// certBodyPush offers one body to a node.
type certBodyPush struct {
	Schema  uint8
	Cluster [32]byte
	// Body is a signed body to keep. Prepared is instead the receipt of an
	// upload that a node which is not a voter sealed: a voter checks it
	// against the committed record, seals it again under its own key and
	// makes the first body.
	Body     certstore.CertBody
	Prepared *certstore.Certificate `json:",omitempty"`
}

// certPushReply says whether the body was kept.
type certPushReply struct {
	Schema  uint8
	Applied bool
}

// certPeer is a node that may hold bodies. The real one is an SFCP session;
// tests use a fake one.
type certPeer interface {
	ID() string
	Pull(ctx context.Context, have []certHave) (certBodyReply, error)
	Push(ctx context.Context, b certstore.CertBody) (bool, error)
	// Prepared hands a voter the receipt of an upload this node sealed.
	Prepared(ctx context.Context, c certstore.Certificate) (bool, error)
}

// haveOf lists the version held for each live record, in id order.
func haveOf(store certstore.LiveStore, book certstore.RecordBook) []certHave {
	have := make([]certHave, 0, len(book.Records))
	for _, r := range book.Records {
		if !r.Disabled() {
			have = append(have, certHave{ID: r.ID, Version: store.Version(r.ID)})
		}
	}
	return have
}

// Pull brings in the bodies the peers have that this node lacks or holds an
// older version of. Peers are tried in order; one that fails is passed over
// (and its failure noted once). It stops once every record has a body and one
// peer answered, so a settled node asks one peer and gets an empty reply. It
// returns the number of bodies kept.
func (h *certHolder) Pull(ctx context.Context, store certstore.LiveStore, book certstore.RecordBook, trust func([32]byte) bool, peers []certPeer) (int, error) {
	kept, answered := 0, false
	for _, peer := range peers {
		for {
			have := haveOf(store, book)
			if len(have) == 0 {
				return kept, nil
			}
			reply, err := peer.Pull(ctx, have)
			if err != nil {
				h.mu.Lock()
				h.noteLocked("cert-peer/"+peer.ID(), fmt.Sprintf("cannot pull certificate bodies from %s: %v", peer.ID(), err))
				h.mu.Unlock()
				break
			}
			h.mu.Lock()
			h.clearLocked("cert-peer/"+peer.ID(), fmt.Sprintf("pulling certificate bodies from %s works again", peer.ID()))
			h.mu.Unlock()
			answered = true
			progress := false
			for _, b := range reply.Bodies {
				rec, ok := book.Record(b.ID)
				if !ok || rec.Disabled() {
					continue
				}
				if applied, _ := h.Put(store, rec, b, trust); applied {
					kept++
					progress = true
				}
			}
			if !reply.More || !progress {
				break
			}
		}
		if answered && !slices.ContainsFunc(haveOf(store, book), func(x certHave) bool { return x.Version == 0 }) {
			break
		}
	}
	if !answered {
		return kept, errCertNoPeer
	}
	h.mu.Lock()
	missing := []string{}
	for _, x := range haveOf(store, book) {
		if x.Version == 0 {
			missing = append(missing, x.ID.String())
		}
	}
	if len(missing) > 0 {
		h.noteLocked("cert-missing", fmt.Sprintf("no reachable node has the body of certificate %s", strings.Join(missing, ", ")))
	} else {
		h.clearLocked("cert-missing", "every certificate has a body again")
	}
	h.mu.Unlock()
	return kept, nil
}

var errCertNoPeer = fmt.Errorf("no node answered a certificate body request")

// Offer pushes one body to the peers (the voters) so they can serve it, and
// returns how many kept it. A peer that fails is noted once; the pull loop
// brings the rest in.
func (h *certHolder) Offer(ctx context.Context, b certstore.CertBody, peers []certPeer) int {
	n := 0
	for _, peer := range peers {
		applied, err := peer.Push(ctx, b)
		h.mu.Lock()
		if err != nil {
			h.noteLocked("cert-push/"+peer.ID(), fmt.Sprintf("cannot push certificate %s to %s: %v", b.ID, peer.ID(), err))
		} else {
			h.clearLocked("cert-push/"+peer.ID(), fmt.Sprintf("pushing certificate bodies to %s works again", peer.ID()))
		}
		h.mu.Unlock()
		if applied {
			n++
		}
	}
	return n
}

// answerPull gives the bodies newer than the asker's, up to the size bound.
func answerPull(store certstore.LiveStore, book certstore.RecordBook, q certBodyRequest) certBodyReply {
	reply := certBodyReply{Schema: 1}
	have := map[certstore.CertID]uint64{}
	for _, x := range q.Have {
		have[x.ID] = x.Version
	}
	size := 0
	for _, r := range book.Records {
		if r.Disabled() {
			continue
		}
		b, err := store.Get(r.ID)
		if err != nil || b.Version <= have[r.ID] {
			continue
		}
		raw, err := json.Marshal(b)
		if err != nil {
			continue
		}
		if size+len(raw) > certReplyBytes {
			reply.More = true
			break
		}
		size += len(raw)
		reply.Bodies = append(reply.Bodies, b)
	}
	return reply
}

// serveCertificateBodies answers a pull or a push from a cluster member.
func (r *Runtime) serveCertificateBodies(view cluster.View, caller [32]byte, q certificateRequest) ([]byte, error) {
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.MemberKey(caller) {
		return nil, sfcp.ErrAdmission
	}
	book, err := r.controlPolicy.CertRecords(view.State)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	store := r.certLive()
	if q.Pull != nil {
		if q.Pull.Schema != 1 || q.Pull.Cluster != r.controlPolicy.Cluster || len(q.Pull.Have) > certstore.MaxEntries {
			return nil, sfcp.ErrAdmission
		}
		return json.Marshal(answerPull(store, book, *q.Pull))
	}
	if q.Push.Schema != 1 || q.Push.Cluster != r.controlPolicy.Cluster {
		return nil, sfcp.ErrAdmission
	}
	if q.Push.Prepared != nil {
		applied, err := r.adoptPrepared(view, caller, members, book, *q.Push.Prepared)
		if err != nil {
			return nil, sfcp.ErrAdmission
		}
		return json.Marshal(certPushReply{Schema: 1, Applied: applied})
	}
	rec, ok := book.Record(q.Push.Body.ID)
	if !ok || rec.Disabled() {
		return nil, sfcp.ErrAdmission
	}
	applied, _ := r.certs.Put(store, rec, q.Push.Body, certTrust(members))
	return json.Marshal(certPushReply{Schema: 1, Applied: applied})
}

// certTrust accepts a body signed by a current voter. The leader is a voter.
func certTrust(members membership.Directory) func([32]byte) bool {
	return members.VoterKey
}

func (r *Runtime) certLive() certstore.LiveStore {
	return certstore.LiveStore{DB: r.reports, Cluster: r.controlPolicy.Cluster}
}

// sessionCertPeer is a member reached over SFCP.
type sessionCertPeer struct {
	r    *Runtime
	peer sfcp.Peer
}

func (p sessionCertPeer) ID() string { return p.peer.ID }

func (p sessionCertPeer) ask(ctx context.Context, q certificateRequest) ([]byte, error) {
	body, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, certificateVoterWait)
	defer cancel()
	session, err := p.r.Mesh.Dial(ctx, p.peer)
	if err != nil {
		return nil, err
	}
	return session.FetchCertificateMaterial(ctx, body)
}

func (p sessionCertPeer) Pull(ctx context.Context, have []certHave) (certBodyReply, error) {
	raw, err := p.ask(ctx, certificateRequest{Pull: &certBodyRequest{Schema: 1, Cluster: p.r.controlPolicy.Cluster, Have: have}})
	if err != nil {
		return certBodyReply{}, err
	}
	reply, err := schema.Decode[certBodyReply](raw)
	if err != nil || reply.Schema != 1 {
		return certBodyReply{}, fmt.Errorf("the reply is not understood")
	}
	return reply, nil
}

func (p sessionCertPeer) Push(ctx context.Context, b certstore.CertBody) (bool, error) {
	return p.push(ctx, certBodyPush{Schema: 1, Cluster: p.r.controlPolicy.Cluster, Body: b})
}

func (p sessionCertPeer) Prepared(ctx context.Context, c certstore.Certificate) (bool, error) {
	return p.push(ctx, certBodyPush{Schema: 1, Cluster: p.r.controlPolicy.Cluster, Prepared: &c})
}

func (p sessionCertPeer) push(ctx context.Context, q certBodyPush) (bool, error) {
	raw, err := p.ask(ctx, certificateRequest{Push: &q})
	if err != nil {
		return false, err
	}
	reply, err := schema.Decode[certPushReply](raw)
	if err != nil || reply.Schema != 1 {
		return false, fmt.Errorf("the reply is not understood")
	}
	return reply.Applied, nil
}

// certPeers are the other members this node can reach, voters first (they
// hold every body), then the rest in id order.
func (r *Runtime) certPeers(members membership.Directory, votersOnly bool) []certPeer {
	var voters, others []sfcp.Peer
	for _, entry := range members.Entries {
		key, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil || key == r.commandIdentity().Public {
			continue
		}
		peer, ok := r.Mesh.Peer(sfcp.Identity(key))
		if !ok || !peer.Member {
			continue
		}
		if members.VoterKey(key) {
			voters = append(voters, peer)
		} else if !votersOnly {
			others = append(others, peer)
		}
	}
	byID := func(a, b sfcp.Peer) int { return strings.Compare(a.ID, b.ID) }
	slices.SortFunc(voters, byID)
	slices.SortFunc(others, byID)
	var out []certPeer
	for _, p := range append(voters, others...) {
		out = append(out, sessionCertPeer{r: r, peer: p})
	}
	return out
}

// reconcileCertificateBodies drops the bodies of records that are gone (only
// from a complete committed read) and pulls what this node lacks.
func (r *Runtime) reconcileCertificateBodies(ctx context.Context, view cluster.View) error {
	if r.reports == nil || r.historicalOwner {
		return nil
	}
	book, err := r.controlPolicy.CertRecords(view.State)
	if err != nil {
		r.certs.Sweep(r.certLive(), certstore.RecordBook{}, err)
		return err
	}
	store := r.certLive()
	// A local view can lag: a record it does not show yet is not gone, so only
	// a current view may drop bodies.
	if !view.Local {
		r.certs.Sweep(store, book, nil)
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return err
	}
	// A node that holds no body yet may still be the one that sealed an upload.
	r.publishPrepared(ctx, view, store, book, members)
	if len(haveOf(store, book)) == 0 {
		return nil
	}
	if view.Local {
		return nil
	}
	if r.Engine().IsLeader() {
		resigned := r.certs.Resign(store, book, certTrust(members), func(rec certstore.CertRecord, b certstore.CertBody) (certstore.CertBody, error) {
			return r.resignBody(view, b)
		})
		for _, b := range resigned {
			r.certs.Offer(ctx, b, r.certPeers(members, true))
		}
	}
	_, err = r.certs.Pull(ctx, store, book, certTrust(members), r.certPeers(members, false))
	if err == errCertNoPeer && len(r.certPeers(members, false)) == 0 {
		err = nil // alone in the cluster: nothing to ask
	}
	// The keys of the bodies this node holds follow the bodies.
	if keyErr := r.reconcileCertKeys(ctx, view); err == nil {
		err = keyErr
	}
	return err
}

// publishPrepared makes the first body of each record this node sealed the
// upload of, once Raft has committed the record and no body exists yet. A
// voter signs it itself; any other node hands the receipt to a voter.
func (r *Runtime) publishPrepared(ctx context.Context, view cluster.View, store certstore.LiveStore, book certstore.RecordBook, members membership.Directory) {
	self := r.commandIdentity()
	r.adoptions.expire(time.Now(), 10*time.Minute)
	for _, rec := range book.Records {
		if rec.Source == certstore.SourceAdopted && store.Version(rec.ID) == 0 {
			// An adopted record's first body was prepared by the voter that
			// opened the export (certificate_adopt.go). A disabled one is
			// stored too: it does not serve, but it is kept.
			if body, ok := r.adoptions.take(rec.ID); ok {
				if applied, _ := r.certs.Put(store, rec, body, certTrust(members)); applied {
					r.certs.Offer(ctx, body, r.certPeers(members, true))
				}
			}
			continue
		}
		if rec.Disabled() || rec.Source == certstore.SourceAdopted || store.Version(rec.ID) != 0 {
			continue
		}
		c, err := r.certificateNative().Recover(rec.Creator, rec.Request)
		if err != nil || c.Sealer != self.Public {
			continue
		}
		if members.VoterKey(self.Public) {
			body, err := certstore.SignBody(rec.ID, 1, c, ed25519.PrivateKey(self.Private))
			if err == nil {
				if applied, _ := r.certs.Put(store, rec, body, certTrust(members)); applied {
					r.certs.Offer(ctx, body, r.certPeers(members, true))
				}
			}
			continue
		}
		for _, peer := range r.certPeers(members, true) {
			sp, ok := peer.(sessionCertPeer)
			if !ok {
				continue
			}
			if applied, err := sp.Prepared(ctx, c); err == nil && applied {
				break
			}
		}
	}
}

// adoptPrepared is the voter's side: the receipt must be the one the committed
// record was created for (same creator and request, sealed by the caller, a
// node that may work), and no body may exist yet. The key is opened with the
// voters' key and sealed again under this node's key so the first body is
// signed by a voter.
func (r *Runtime) adoptPrepared(view cluster.View, caller [32]byte, members membership.Directory, book certstore.RecordBook, c certstore.Certificate) (bool, error) {
	if !members.WorkKey(caller) || c.Sealer != caller || c.Cluster != r.controlPolicy.Cluster || c.Validate() != nil {
		return false, certstore.ErrCertificate
	}
	var rec certstore.CertRecord
	found := false
	for _, x := range book.Records {
		if !x.Disabled() && x.Source != certstore.SourceAdopted && x.Creator == c.Metadata.UploadedBy && x.Request == c.Request {
			rec, found = x, true
			break
		}
	}
	if !found {
		return false, certstore.ErrCertificate
	}
	store := r.certLive()
	if store.Version(rec.ID) != 0 {
		return false, nil
	}
	body, err := r.resignBody(view, certstore.CertBody{ID: rec.ID, Version: 0, Certificate: c})
	if err != nil {
		return false, err
	}
	return r.certs.Put(store, rec, body, certTrust(members))
}

// resignBody is b under the leader's signature, one version newer. The key is
// opened from this node's own box and sealed again; it never leaves this call.
func (r *Runtime) resignBody(view cluster.View, b certstore.CertBody) (certstore.CertBody, error) {
	old := b.Certificate
	// Only a node that holds the key's box here resigns: the leader is a voter and
	// got it when the upload was handed over (or pulled it since).
	key, err := r.openCertKey(context.Background(), view, old.Metadata.ID, old.KeyID, true)
	if err != nil {
		return certstore.CertBody{}, err
	}
	defer clear(key)
	m, err := certstore.OpenMaterial(old, key)
	if err != nil {
		return certstore.CertBody{}, err
	}
	defer m.Clear()
	c, err := certstore.Seal(old.Cluster, old.Metadata.UploadedBy, old.Request, old.Metadata.UploadedAt, m, key, ed25519.PrivateKey(r.commandIdentity().Private))
	if err != nil {
		return certstore.CertBody{}, err
	}
	return certstore.SignBody(b.ID, b.Version+1, c, ed25519.PrivateKey(r.commandIdentity().Private))
}
