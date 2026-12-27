// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"crypto/ed25519"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportopen"
)

// Adopting a certificate of an old cluster. The export carries the public
// chain and names in Data and the private key in a box sealed to the new
// cluster's import key. The adopt handler (leader) calls PrepareAdoption: it
// checks the chain is the one the old id names, opens the box with the AAD the
// export used, checks the key belongs to the chain, and seals the key again
// with the new cluster's key into a body. The key exists in clear only inside
// the call; no error, log or record carries it.

// AdoptKind is the Kind of a certificate in an export bundle.
const AdoptKind = "certs"

// Why an adoption was refused. An error never says more than this.
const (
	AdoptKindMismatch = "kind"    // not a certificate item
	AdoptBadData      = "data"    // Data is not what the export writes
	AdoptOldID        = "old-id"  // the old id is not a fingerprint
	AdoptChain        = "chain"   // the chain is not the one the old id names
	AdoptNoBox        = "no-key"  // the item carries no sealed key
	AdoptOpen         = "open"    // the box does not open (recipient, bundle, item, tamper)
	AdoptKeyMismatch  = "key"     // the key is not the chain's key
	AdoptDigest       = "digest"  // the digest is not a SHA-256
	AdoptInvalid      = "invalid" // the chain cannot be kept (expired, no names)
	AdoptNames        = "names"   // a name is not covered by the chain
	AdoptSeal         = "seal"    // sealing the key again failed
)

// AdoptRefusal is a refused adoption.
type AdoptRefusal struct{ Reason string }

func (e *AdoptRefusal) Error() string        { return "certificate adoption refused: " + e.Reason }
func (e *AdoptRefusal) Is(target error) bool { return target == ErrCertificate }

func adoptRefuse(reason string) error { return &AdoptRefusal{Reason: reason} }

// AdoptData is the Data the export writes for a certificate.
type AdoptData struct {
	Names  []string
	Source string
	Chain  string
	// Disabled is a certificate the old cluster had switched off: it is
	// adopted already disabled, so it is kept and does not serve.
	Disabled   bool   `json:",omitempty"`
	DisabledBy string `json:",omitempty"`
}

// PrepareAdoption turns one exported certificate into the record and the first
// body of its adoption. newID is the 64-bit id the new cluster gives it; keyFor
// returns the 32-byte data key that seals it, given the opened material (the app
// draws it and hands it to the holders, proving it holds the private key, which
// only the material can show); open opens this voter's own box of the item (the
// caller holds the voter's seal key, and exportopen.ErrNoBox means the export
// has no box for it); sealer is the leader's identity key.
func PrepareAdoption(a exportbundle.Adoption, open func(exportbundle.Adoption) ([]byte, error), newID CertID, cluster [32]byte, user, request string, at int64, keyFor func(Material) ([]byte, error), sealer ed25519.PrivateKey) (CertRecord, CertBody, error) {
	if a.Kind != AdoptKind {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptKindMismatch)
	}
	old, ok := ParseID(a.OldID)
	if !ok {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptOldID)
	}
	// The digest is recomputed from the item, never taken from the client:
	// AdoptStatus tells the same export from another by it.
	var digest [32]byte
	if a.Digest != exportbundle.AdoptionDigest(a) {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptDigest)
	}
	if raw, err := hex.DecodeString(a.Digest); err != nil || len(raw) != len(digest) {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptDigest)
	} else {
		copy(digest[:], raw)
	}
	var d AdoptData
	if err := json.Unmarshal(a.Data, &d); err != nil || len(d.Names) == 0 || d.Chain == "" {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptBadData)
	}
	chain := []byte(d.Chain)
	in, err := Inspect(chain, at)
	if err != nil || in.Metadata.ID != old {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptChain)
	}
	if len(a.Boxes) == 0 {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptNoBox)
	}
	if in.Invalid != "" {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptInvalid)
	}
	for _, name := range d.Names {
		if !in.Metadata.Covers(name) {
			return CertRecord{}, CertBody{}, adoptRefuse(AdoptNames)
		}
	}
	plain, err := open(a)
	if errors.Is(err, exportopen.ErrNoBox) {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptNoBox)
	}
	if err != nil {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptOpen)
	}
	m := Material{Chain: chain, Key: plain}
	defer m.Clear()
	if _, err := tls.X509KeyPair(m.Chain, m.Key); err != nil {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptKeyMismatch)
	}
	key, err := keyFor(m)
	if err != nil {
		return CertRecord{}, CertBody{}, err
	}
	defer clear(key)
	c, err := Seal(cluster, user, request, at, m, key, sealer)
	if err != nil {
		if errors.Is(err, ErrCertificate) {
			return CertRecord{}, CertBody{}, adoptRefuse(AdoptSeal)
		}
		return CertRecord{}, CertBody{}, err
	}
	body, err := SignBody(newID, 1, c, sealer)
	if err != nil {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptSeal)
	}
	rec := CertRecord{ID: newID, Names: d.Names, Source: SourceAdopted, Creator: user, Request: request,
		Adopted: &CertAdopted{OldID: old, ExportDigest: digest, OldRevision: a.OldRevision}}
	if d.Disabled {
		if len(d.DisabledBy) > 128 {
			return CertRecord{}, CertBody{}, adoptRefuse(AdoptBadData)
		}
		rec.DisabledBy, rec.DisabledAt = d.DisabledBy, at
		if rec.DisabledBy == "" {
			rec.DisabledBy = user
		}
	}
	if rec.Validate() != nil || body.Verify(rec, func(s [32]byte) bool { return s == c.Sealer }) != nil {
		return CertRecord{}, CertBody{}, adoptRefuse(AdoptNames)
	}
	return rec, body, nil
}

// AdoptStatus says what the book holds for an old fingerprint: none, the same
// export ("same", adopting again changes nothing) or another ("other", the
// export changed after it was adopted: a conflict, never an overwrite).
func (b RecordBook) AdoptStatus(old ID, digest [32]byte) (CertRecord, string) {
	r, ok := b.ByOldID(old)
	switch {
	case !ok:
		return CertRecord{}, "none"
	case r.Adopted.ExportDigest == digest:
		return r, "same"
	}
	return r, "other"
}
