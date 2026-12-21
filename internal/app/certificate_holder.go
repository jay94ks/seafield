// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"sync"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/logsub"
)

// certHolder is a node's side of the live certificate store: the bodies it
// holds (certstore.LiveStore, bbolt) and the verdict on each of them.
//
// A handshake's host name is not trusted input: it may be any sub-name of a
// wildcard record. So nothing here is keyed by host. The verdict on a body
// (does it verify against its record and a signer the view trusts) is kept
// per record id, which the record book bounds, and is reused until the body,
// the membership epoch or the records change; the host only picks which
// records are candidates (name matching, no cryptography). Logs are per
// record id as well.
type certHolder struct {
	mu       sync.Mutex
	gen      uint64
	verified map[certstore.CertID]verdict
	// served is the version of each certificate's body that last verified and
	// served. It survives a change of the membership or of any other body, so a
	// body whose signer left the voters keeps serving until a newer body (re-
	// signed by a current voter) replaces it, whatever else happens meanwhile.
	// It is memory only: a restart has none, and an unverifiable body does not
	// serve. Its keys are record ids; Sweep drops the ones that are gone.
	served map[certstore.CertID]uint64
	key    verdictKey
	// noted is the last text logged per key (a certificate passed over, a
	// refused body, a skipped sweep): each is logged once when it appears or
	// changes and once when it clears. Its keys are record ids or fixed names,
	// never host names.
	noted map[string]string
}

type verdictKey struct{ epoch, gen uint64 }

type verdict struct {
	body   certstore.CertBody
	reason string // "" when the body can serve
}

// Plan is what the node serves host with at `at`. epoch changes whenever the
// set of keys trust accepts changes (the membership revision). The plan is
// computed from the verdict cache: it calls Verify at most once per record
// per body version, however many hosts ask.
func (h *certHolder) Plan(store certstore.LiveStore, book certstore.RecordBook, trust func([32]byte) bool, epoch uint64, host string, at int64) certstore.Plan {
	h.mu.Lock()
	defer h.mu.Unlock()
	if key := (verdictKey{epoch: epoch, gen: h.gen}); h.verified == nil || h.key != key {
		h.verified, h.key = map[certstore.CertID]verdict{}, key
	}
	load := func(r certstore.CertRecord) (certstore.CertBody, string) {
		v, ok := h.verified[r.ID]
		if !ok {
			v = h.judge(store, r, trust)
			switch {
			case v.reason == "":
				if h.served == nil {
					h.served = map[certstore.CertID]uint64{}
				}
				h.served[r.ID] = v.body.Version
			case v.reason == certstore.RefuseSigner && v.body.Version != 0 && h.served[r.ID] == v.body.Version && v.body.Authentic():
				v.reason = ""
				h.noteLocked("cert-grace/"+r.ID.String(), fmt.Sprintf("certificate %s keeps serving a body whose signer is no longer a voter until a voter re-signs it", r.ID))
			}
			h.verified[r.ID] = v
		}
		if v.reason == "" {
			h.clearLocked("cert-skip/"+r.ID.String(), fmt.Sprintf("certificate %s can serve again", r.ID))
		}
		return v.body, v.reason
	}
	plan := certstore.Serving(book.Records, host, load, at)
	for _, s := range plan.Skipped {
		h.noteLocked("cert-skip/"+s.ID.String(), fmt.Sprintf("certificate %s is passed over (%s) and an older certificate serves instead", s.ID, s.Reason))
	}
	return plan
}

// judge reads the body held for r and checks it. Verify runs here only.
func (h *certHolder) judge(store certstore.LiveStore, r certstore.CertRecord, trust func([32]byte) bool) verdict {
	b, err := store.Get(r.ID)
	if err != nil {
		return verdict{reason: certstore.SkipNotLoaded}
	}
	if err := b.Verify(r, trust); err != nil {
		return verdict{body: b, reason: certstore.RefusalReason(err)}
	}
	return verdict{body: b}
}

// Put keeps a body a record accepts. A body that is not newer changes nothing
// and is not an event. Any other refusal is logged with its reason until the
// next body of that certificate is kept.
func (h *certHolder) Put(store certstore.LiveStore, r certstore.CertRecord, b certstore.CertBody, trust func([32]byte) bool) (bool, error) {
	applied, err := store.Put(r, b, trust)
	key := "cert-body/" + r.ID.String()
	var refusal *certstore.Refusal
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case err == nil:
		h.gen++
		h.clearLocked(key, fmt.Sprintf("certificate %s version %d is kept", r.ID, b.Version))
		h.clearLocked("cert-grace/"+r.ID.String(), fmt.Sprintf("certificate %s serves a body signed by a current voter again", r.ID))
	case errors.As(err, &refusal) && refusal.Reason == certstore.RefuseStale:
	case errors.As(err, &refusal):
		h.noteLocked(key, fmt.Sprintf("certificate %s version %d refused: %s", r.ID, b.Version, refusal.Reason))
	default:
		h.noteLocked(key, fmt.Sprintf("certificate %s version %d not kept: %v", r.ID, b.Version, err))
	}
	return applied, err
}

// Sweep drops the bodies of records that are gone. It runs only on a complete
// committed record list; a failed or partial read keeps every body and says so.
func (h *certHolder) Sweep(store certstore.LiveStore, book certstore.RecordBook, readErr error) {
	dropped, err := store.Sweep(book.Records, readErr)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		h.noteLocked("cert-sweep", fmt.Sprintf("certificate bodies are kept, the sweep did not run: %v", err))
		return
	}
	h.clearLocked("cert-sweep", "certificate sweep runs again")
	if len(dropped) > 0 {
		h.gen++
		for _, id := range dropped {
			delete(h.noted, "cert-body/"+id.String())
			delete(h.noted, "cert-skip/"+id.String())
			delete(h.noted, "cert-grace/"+id.String())
			delete(h.served, id)
		}
	}
}

const maxNoted = 4096

// noteLocked logs text at warning when it is new or changed for key.
func (h *certHolder) noteLocked(key, text string) {
	if h.noted[key] == text {
		return
	}
	if h.noted == nil || len(h.noted) >= maxNoted {
		h.noted = map[string]string{}
	}
	h.noted[key] = text
	logsub.Warnf(logsub.Cert, "%s", text)
}

// clearLocked logs exit once when key was noted.
func (h *certHolder) clearLocked(key, exit string) {
	if _, was := h.noted[key]; !was {
		return
	}
	delete(h.noted, key)
	logsub.Infof(logsub.Cert, "%s", exit)
}

// Resign makes a new version of every body whose signer is no longer trusted
// (it left the voters), so the certificate keeps serving once the grace of the
// old body ends. reseal opens the sealed key and signs as the caller; it runs
// only on the leader. The new bodies are kept here and returned so the caller
// can offer them to the voters. Nothing here writes Raft. A failure is logged
// once and tried again on the next pass.
func (h *certHolder) Resign(store certstore.LiveStore, book certstore.RecordBook, trust func([32]byte) bool, reseal func(certstore.CertRecord, certstore.CertBody) (certstore.CertBody, error)) []certstore.CertBody {
	var out []certstore.CertBody
	for _, r := range book.Records {
		if r.Disabled() {
			continue
		}
		b, err := store.Get(r.ID)
		if err != nil || b.ID != r.ID || trust(b.Certificate.Sealer) || !b.Authentic() {
			continue
		}
		key := "cert-resign/" + r.ID.String()
		nb, err := reseal(r, b)
		if err == nil {
			var applied bool
			if applied, err = h.Put(store, r, nb, trust); err == nil && !applied {
				continue // another voter's newer body is already kept
			} else if err == nil {
				out = append(out, nb)
			}
		}
		if err != nil {
			h.mu.Lock()
			h.noteLocked(key, fmt.Sprintf("certificate %s is signed by a node that is no longer a voter and cannot be signed again: %v", r.ID, err))
			h.mu.Unlock()
			continue
		}
		h.mu.Lock()
		delete(h.noted, key)
		h.mu.Unlock()
		logsub.Infof(logsub.Cert, "certificate %s was signed by a node that is no longer a voter and is signed again as version %d", r.ID, nb.Version)
	}
	return out
}
