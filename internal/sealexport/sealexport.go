// SPDX-License-Identifier: Apache-2.0

// Package sealexport is the 0.1.2.44 "seal these items to recipient X" call of
// the old cluster: a read-only, admin-only request that returns secret values
// and certificate keys already sealed to the new cluster's import public key,
// so the old master key and the plaintext never leave the cluster.
//
// The caller (the 0.2 exporter) builds each item's associated data with
// exportbundle.AAD; this package only checks that the AAD names the actual
// recipient, opens the value through the Source, seals it with exportseal and
// clears the plaintext. Any problem refuses the whole request naming only the
// old ID: there is no partial answer and no value, reason or AAD in an error.
package sealexport

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
)

// Item kinds.
const (
	KindSecret = "secrets"
	KindCert   = "certs"
	// KindCredential is a builtin password, token or recovery-card verifier
	// of an account; its old ID is the credential's VerifierRef.
	KindCredential = "user-credentials"
)

// Limits of one call.
const (
	MaxItems    = 256
	MaxOldID    = 256
	MaxAAD      = 1024
	MaxResponse = 64 << 20
)

// Item is one value to seal.
type Item struct {
	Kind  string
	OldID string
	AAD   []byte
}

// Request is the call's input.
type Request struct {
	Recipient [32]byte
	Items     []Item
}

// Box is one sealed answer; the response lists them in request order.
type Box struct {
	Kind  string
	OldID string
	// OldRevision is the item's revision when it was sealed, so the exporter
	// can fail when it differs from its snapshot (it never mixes two moments).
	OldRevision uint64
	Box         []byte
	// Tag is the content tag of the value (exportbundle.ContentTag); it is in
	// the box's associated data, so the box opens only under it.
	Tag string
}

// Source opens the value of one item with the old master key and returns the
// item's current revision with it. The caller of Seal does not clear the
// returned slice; Seal does.
type Source interface {
	Open(kind, oldID string) (value []byte, revision uint64, err error)
	// ContentKey is the key of the content tags of this call: derived from the
	// old cluster's master key for the export (never the master key itself),
	// with the old cluster's ID. Seal wipes the key when the call ends.
	ContentKey() (key []byte, cluster [32]byte, err error)
}

// boxName says which value of an item a box holds. Today every item has one.
func boxName(kind string) string {
	switch kind {
	case KindCert:
		return "key"
	case KindCredential:
		return "verifier"
	}
	return "value"
}

// Refusal is the one error: the request is refused as a whole. OldID names the
// item at fault (empty for a problem with the request itself).
type Refusal struct{ OldID string }

func (r Refusal) Error() string {
	if r.OldID == "" {
		return "sealexport: request refused"
	}
	return "sealexport: refused at " + r.OldID
}

// ErrTooLarge is returned when the sealed response would exceed MaxResponse.
var ErrTooLarge = errors.New("sealexport: response too large")

// Fingerprint is the audit identity of a recipient key: the first 16 bytes of
// its SHA-256, in hex.
func Fingerprint(recipient [32]byte) string {
	sum := sha256.Sum256(recipient[:])
	return hex.EncodeToString(sum[:16])
}

// aadNames reports whether aad is an export item AAD (the length-prefixed
// fields of exportbundle.AAD: tag, kind, old ID, data digest, bundle ID,
// recipient) that names this kind, old ID and recipient.
func aadNames(aad []byte, kind, oldID string, recipient [32]byte) bool {
	var fields [][]byte
	for len(aad) > 0 {
		if len(aad) < 4 {
			return false
		}
		n := int(binary.BigEndian.Uint32(aad))
		aad = aad[4:]
		if n > len(aad) {
			return false
		}
		fields = append(fields, aad[:n])
		aad = aad[n:]
	}
	return len(fields) == 6 && string(fields[0]) == "exportseal-item" && string(fields[1]) == kind && string(fields[2]) == oldID && len(fields[3]) == sha256.Size && string(fields[5]) == string(recipient[:])
}

// Check validates the request's shape and that every AAD names the actual
// recipient. It reads no value.
func (q Request) Check() error {
	if q.Recipient == ([32]byte{}) || len(q.Items) == 0 || len(q.Items) > MaxItems {
		return Refusal{}
	}
	seen := map[[2]string]bool{}
	for _, it := range q.Items {
		k := [2]string{it.Kind, it.OldID}
		if (it.Kind != KindSecret && it.Kind != KindCert && it.Kind != KindCredential) || it.OldID == "" || len(it.OldID) > MaxOldID || len(it.AAD) == 0 || len(it.AAD) > MaxAAD || seen[k] {
			return Refusal{OldID: it.OldID}
		}
		seen[k] = true
		if !aadNames(it.AAD, it.Kind, it.OldID, q.Recipient) {
			return Refusal{OldID: it.OldID}
		}
	}
	return nil
}

// Seal answers the request: every item opened through src and sealed to the
// recipient, in request order. Plaintext is cleared on every path.
func Seal(q Request, src Source) ([]Box, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	out := make([]Box, 0, len(q.Items))
	total := 0
	key, cluster, err := src.ContentKey()
	if err != nil || len(key) == 0 {
		clear(key)
		return nil, Refusal{}
	}
	defer clear(key)
	for _, it := range q.Items {
		value, revision, err := src.Open(it.Kind, it.OldID)
		if err != nil || len(value) == 0 {
			clear(value)
			return nil, Refusal{OldID: it.OldID}
		}
		// The tag exists only here, where the value is: the box is bound to it
		// by adding it to the associated data the exporter sent.
		tag := exportbundle.ContentTag(key, cluster, it.Kind, it.OldID, boxName(it.Kind), value)
		box, err := exportseal.Seal(q.Recipient, exportbundle.WithTag(it.AAD, tag), value)
		clear(value)
		if err != nil {
			return nil, Refusal{OldID: it.OldID}
		}
		total += len(box)
		if total > MaxResponse {
			return nil, ErrTooLarge
		}
		out = append(out, Box{Kind: it.Kind, OldID: it.OldID, OldRevision: revision, Box: box, Tag: tag})
	}
	return out, nil
}
