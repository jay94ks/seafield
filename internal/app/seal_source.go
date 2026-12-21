// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sealexport"
	"github.com/jay94ks/seafield/internal/secrets"
)

// sealSource opens the values of the seal-export call on this voter. Secret
// old IDs are "<realm>/<object id>" (the realm is empty for the cluster's own
// tree, so "/token"); certificate old IDs are the leaf SHA-256 in hex.
type sealSource struct {
	r   *Runtime
	ctx context.Context
}

// certificateRevision is the revision reported for a certificate: its key
// belongs to its id (a renewal is a new certificate under a new id), so the
// value under one id never changes.
const certificateRevision = 1

// credentialRevision is the revision reported for a credential verifier: the
// record under one reference is written once (its reference always ends @1).
const credentialRevision = 1

func (r *Runtime) sealSource(ctx context.Context) sealexport.Source { return sealSource{r, ctx} }

// Open returns the plaintext value of the item and the revision of the item
// that owns it, both read from the same committed view. The caller clears the
// value. Every failure is the same error: the call's refusal names the item
// and nothing else, and the reason is logged here without a value.
func (s sealSource) Open(kind, oldID string) ([]byte, uint64, error) {
	r := s.r
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.reports == nil {
		return nil, 0, errSealItem
	}
	view, err := r.physicalOwners()[0].currentView(s.ctx)
	if err != nil || view.Local {
		sealWhy(kind, oldID, "no current cluster view")
		return nil, 0, errSealItem
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(r.commandIdentity().Public) {
		sealWhy(kind, oldID, "this node is not a voter")
		return nil, 0, errSealItem
	}
	if !r.controlPolicy.Exportable(view.State) {
		// The last gate, whichever call reached it: this voter's own committed
		// view says the cluster is not exportable.
		logsub.Changed(logsub.Vault, "seal-export/voter-exportable", "seal-export: %s %q cannot be opened: the cluster's exportable setting is off", kind, oldID)
		return nil, 0, errSealItem
	}
	logsub.ClearChanged(logsub.Vault, "seal-export/voter-exportable")
	master, err := r.certificateMaster()
	if err != nil {
		sealWhy(kind, oldID, "the master key is not readable")
		return nil, 0, errSealItem
	}
	defer clear(master)
	switch kind {
	case sealexport.KindSecret:
		realm, id, ok := strings.Cut(oldID, "/")
		if !ok || id == "" {
			sealWhy(kind, oldID, "the old id is not realm/id")
			return nil, 0, errSealItem
		}
		vault, err := r.controlPolicy.Vault(view.State)
		if err != nil {
			sealWhy(kind, oldID, "the vault is unreadable")
			return nil, 0, errSealItem
		}
		tree, ok := vault.Trees[realm]
		if !ok {
			sealWhy(kind, oldID, "no such realm")
			return nil, 0, errSealItem
		}
		_, holding, ok := tree.SealTarget(id)
		if !ok {
			sealWhy(kind, oldID, "no published builtin value")
			return nil, 0, errSealItem
		}
		if r.vault.builtin == nil {
			sealWhy(kind, oldID, "this node has no builtin store")
			return nil, 0, errSealItem
		}
		sealed, err := r.vault.builtin.Get(holding.Digest)
		if err != nil {
			if !r.fillBuiltin(s.ctx, members, realm, holding) {
				sealWhy(kind, oldID, "no holder answered with the value")
				return nil, 0, errSealItem
			}
			sealed, err = r.vault.builtin.Get(holding.Digest)
		}
		if err != nil || sealed.Cluster != r.controlPolicy.Cluster || sealed.Realm != realm || sealed.Object != holding.Object || sealed.Revision != holding.Revision {
			sealWhy(kind, oldID, "the stored value is not the published revision")
			return nil, 0, errSealItem
		}
		values, err := secrets.OpenBuiltinValue(master, sealed)
		if err != nil {
			sealWhy(kind, oldID, "the stored value does not open with the master key")
			return nil, 0, errSealItem
		}
		raw, err := json.Marshal(values)
		for _, v := range values {
			clear(v)
		}
		if err != nil {
			return nil, 0, errSealItem
		}
		return raw, holding.Revision, nil
	case sealexport.KindCert:
		id, ok := certstore.ParseID(oldID)
		if !ok {
			sealWhy(kind, oldID, "the old id is not a certificate id")
			return nil, 0, errSealItem
		}
		catalog, err := r.controlPolicy.Certificates(view.State)
		if err != nil {
			sealWhy(kind, oldID, "the certificate catalog is unreadable")
			return nil, 0, errSealItem
		}
		entry, ok := catalog.Entry(id)
		if !ok {
			sealWhy(kind, oldID, "no such certificate")
			return nil, 0, errSealItem
		}
		key, err := certstore.Derive(master, id)
		if err != nil {
			return nil, 0, errSealItem
		}
		defer clear(key)
		material, err := certstore.OpenMaterial(entry.Certificate, key)
		if err != nil {
			sealWhy(kind, oldID, "the certificate key does not open")
			return nil, 0, errSealItem
		}
		clear(material.Chain)
		return material.Key, certificateRevision, nil
	case sealexport.KindCredential:
		// The verifier of a builtin credential: the record is sealed in
		// Raft under the master key; the old ID is its VerifierRef. A record
		// of an external provider is not here and is refused.
		rec, found, err := builtinLedger{r}.Record(s.ctx, credentials.BuiltinID(oldID))
		if err != nil || !found || rec.Reference != oldID {
			sealWhy(kind, oldID, "no builtin credential record for this reference")
			return nil, 0, errSealItem
		}
		if rec.Consumed {
			sealWhy(kind, oldID, "a single-use credential that was already used")
			return nil, 0, errSealItem
		}
		material, err := credentials.OpenBuiltin(master, rec)
		if err != nil {
			sealWhy(kind, oldID, "the credential record does not open with the master key")
			return nil, 0, errSealItem
		}
		return material, credentialRevision, nil
	}
	return nil, 0, errSealItem
}

var errSealItem = errors.New("seal-export: the item cannot be opened")

// sealWhy logs the specific reason an item could not be opened: the kind and
// old ID and a reason class, never a value.
func sealWhy(kind, oldID, why string) {
	logsub.Warnf(logsub.Vault, "seal-export: %s %q cannot be opened: %s", kind, oldID, why)
}
