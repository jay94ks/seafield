// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// maxPendingAdoptions bounds the bodies a voter holds for adoptions whose
// record is not committed yet.
const maxPendingAdoptions = 64

// adoptedBodies are the first bodies of adopted certificates, prepared before
// their records are committed. A body is published (publishPrepared) once the
// record is in the book, and dropped then or when the book no longer holds a
// record for it after a while.
type adoptedBodies struct {
	mu   sync.Mutex
	body map[certstore.CertID]pendingAdoption
}

type pendingAdoption struct {
	body certstore.CertBody
	at   time.Time
}

func (a *adoptedBodies) put(b certstore.CertBody) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.body == nil {
		a.body = map[certstore.CertID]pendingAdoption{}
	}
	if _, held := a.body[b.ID]; !held && len(a.body) >= maxPendingAdoptions {
		return false
	}
	a.body[b.ID] = pendingAdoption{body: b, at: time.Now()}
	return true
}

func (a *adoptedBodies) take(id certstore.CertID) (certstore.CertBody, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.body[id]
	delete(a.body, id)
	return p.body, ok
}

// expire drops the bodies whose record never came.
func (a *adoptedBodies) expire(now time.Time, ttl time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for id, p := range a.body {
		if now.Sub(p.at) > ttl {
			delete(a.body, id)
		}
	}
}

// adoptedCertificateID is the 64-bit id an adoption gets: derived from who
// asked and under which request, so a resent request gets the same id.
func adoptedCertificateID(user, request string) certstore.CertID {
	sum := sha256.Sum256([]byte("sfc-cert-adopt-id\x00" + user + "\x00" + request))
	if id := certstore.CertID(binary.BigEndian.Uint64(sum[:8])); id != 0 {
		return id
	}
	return 1
}

// adoptCertificate is the voter's side of adopt-certificate: it opens the
// exported key with the import key, checks it against the exported chain,
// seals it as this cluster's certificate and signs the first body. It answers
// the record to commit; the body waits here until the record is in the book.
// Nothing is written to Raft. An export adopted already answers the record
// that holds it, and prepares the body again when this voter lost it.
func (r *Runtime) adoptCertificate(ctx context.Context, view cluster.View, session access.Session, q api.AdoptCertificateQuery) (api.AdoptCertificateReply, string) {
	a := q.Adoption
	refuse := func(code, reason string) (api.AdoptCertificateReply, string) {
		logsub.Changed(logsub.Vault, "adopt-certificate", "adopt-certificate %s: refused: %s", a.OldID, reason)
		return api.AdoptCertificateReply{}, code
	}
	self := r.commandIdentity()
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(self.Public) {
		return refuse("unavailable", "this node is not a voter, which signs the first body")
	}
	book, err := r.controlPolicy.CertRecords(view.State)
	if err != nil {
		return refuse("unavailable", "the certificate records are unreadable")
	}
	old, ok := certstore.ParseID(a.OldID)
	if !ok {
		return refuse("invalid", "the old id is not a certificate fingerprint")
	}
	var digest [32]byte
	if raw, ok := certstore.ParseID(a.Digest); ok {
		digest = raw
	}
	newID, user := adoptedCertificateID(session.User, q.Request), session.User
	at := time.Now().Unix()
	if rec, status := book.AdoptStatus(old, digest); status == "other" {
		return refuse("refused", "another export of this certificate was adopted already")
	} else if status == "same" {
		// Adopted already. The same item again changes nothing, except that a
		// voter that lost the first body makes it again for the record.
		store := r.certLive()
		if store.Version(rec.ID) == 0 {
			if _, body, err := r.prepareAdoption(ctx, view, a, rec.ID, rec.Creator, rec.Request, at); err == nil {
				if applied, _ := r.certs.Put(store, rec, body, certTrust(members)); applied {
					r.certs.Offer(ctx, body, r.certPeers(members, true))
				}
			}
		}
		logsub.ClearChanged(logsub.Vault, "adopt-certificate")
		return api.AdoptCertificateReply{Record: rec}, "ok"
	}
	rec, body, err := r.prepareAdoption(ctx, view, a, newID, user, q.Request, at)
	if err != nil {
		var refused *certstore.AdoptRefusal
		if errors.As(err, &refused) {
			return refuse("refused", "the item cannot be opened: "+refused.Reason)
		}
		return refuse("unavailable", "the item could not be prepared")
	}
	if !r.adoptions.put(body) {
		return refuse("unavailable", "too many adoptions wait for their records; retry later")
	}
	logsub.ClearChanged(logsub.Vault, "adopt-certificate")
	return api.AdoptCertificateReply{Record: rec}, "ok"
}

// prepareAdoption opens the item with the import key and seals it for this
// cluster under a new data key that is handed to the voters.
func (r *Runtime) prepareAdoption(ctx context.Context, view cluster.View, a exportbundle.Adoption, id certstore.CertID, user, request string, at int64) (certstore.CertRecord, certstore.CertBody, error) {
	open, err := r.controlPolicy.ImportKey(view.State)
	if err != nil || !open.Open {
		return certstore.CertRecord{}, certstore.CertBody{}, errors.New("the cluster is not open to an import")
	}
	private, err := r.deriveImportKey(ctx, open.Epoch)
	if err != nil {
		return certstore.CertRecord{}, certstore.CertBody{}, err
	}
	defer private.Destroy()
	old, _ := certstore.ParseID(a.OldID)
	return certstore.PrepareAdoption(a, private, private.Public(), id, r.controlPolicy.Cluster, user, request, at, func(m certstore.Material) ([]byte, error) {
		// A retry of the same adoption finds the key it drew the first time.
		return r.uploadCertKey(ctx, view, old, m, at)
	}, ed25519.PrivateKey(r.commandIdentity().Private))
}
