// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"crypto/ed25519"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/jay94ks/seafield/internal/storage"
	bolt "go.etcd.io/bbolt"
)

// The 0.2 certificate store splits a certificate in two. Raft keeps only the
// fixed facts (CertRecord: a 64-bit id, the names it is for, who made it, that
// it was disabled or adopted). The chain and the sealed key hang off that id
// as live data (CertBody): each holder keeps one current version in its own
// bbolt file, a renewal only raises the version and writes no Raft entry, and
// a body that is not newer or not signed by the record's sealer is refused.

// CertID is the 64-bit id of a stored certificate. It is chosen when the
// record is created and stays through every renewal. It is not the leaf
// fingerprint (ID), which changes with each renewal.
type CertID uint64

func (id CertID) String() string {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(id))
	return hex.EncodeToString(b[:])
}

// ParseCertID reads the 16 hex digits of CertID.String.
func ParseCertID(s string) (CertID, bool) {
	if len(s) != 16 {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 16, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	return CertID(n), true
}

// Where a certificate came from.
const (
	SourceACME    = "acme"
	SourceUpload  = "upload"
	SourceAdopted = "adopted"
)

// Why a body is not kept. A Refusal is also ErrCertificate (a full store is
// ErrBodyLimit), so a caller that only cares that it was refused need not tell
// the reasons apart; a node logs each reason once when it appears and once
// when it clears.
const (
	RefuseID      = "id"            // the body is another record's
	RefuseCluster = "cluster"       // the body is another cluster's
	RefuseSigner  = "signer"        // the signing key is not a voter or the leader
	RefuseSig     = "signature"     // the signature does not cover this body
	RefuseNames   = "names"         // the chain does not cover the record's names
	RefuseInvalid = "certificate"   // the certificate itself is not valid
	RefuseRecord  = "record"        // the record is not valid
	RefuseSize    = "size"          // the body is larger than a body may be
	RefuseStale   = "stale-version" // a body of this version or a newer one is held
	RefuseFull    = "full"          // the store holds as many certificates as it may
)

// Refusal says why a body was not kept.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return "certificate body refused: " + r.Reason }

func (r *Refusal) Is(target error) bool {
	if r.Reason == RefuseFull {
		return target == ErrBodyLimit
	}
	return target == ErrCertificate
}

func refuse(reason string) error { return &Refusal{Reason: reason} }

// MaxNames bounds the names one record is created for.
const MaxNames = 16

// MaxBodyBytes bounds one stored body (chain, sealed key and receipt).
const MaxBodyBytes = 32 << 10

// CertAdopted says which certificate of an old cluster a record came from. The
// old fingerprint keeps resolving to the record that adopted it.
type CertAdopted struct {
	OldID        ID
	ExportDigest [32]byte
	OldRevision  uint64
}

// CertRecord is what Raft keeps of a certificate.
type CertRecord struct {
	ID     CertID
	Names  []string
	Source string
	// Creator is the user (or "acme") that made the record.
	Creator string
	// Request is the request id of the signed change that created the record,
	// so the body prepared for it can be tied to that change.
	Request         string
	CreatedRevision uint64
	DisabledBy      string       `json:",omitempty"`
	DisabledAt      int64        `json:",omitempty"`
	Adopted         *CertAdopted `json:",omitempty"`
}

func (r CertRecord) Disabled() bool { return r.DisabledAt != 0 }

// Validate checks the record alone.
func (r CertRecord) Validate() error {
	if r.ID == 0 || len(r.Names) == 0 || len(r.Names) > MaxNames || r.Creator == "" || len(r.Creator) > 128 || r.Request == "" || len(r.Request) > 256 {
		return ErrCertificate
	}
	if r.Source != SourceACME && r.Source != SourceUpload && r.Source != SourceAdopted || (r.Adopted != nil) != (r.Source == SourceAdopted) {
		return ErrCertificate
	}
	seen := map[string]bool{}
	for _, name := range r.Names {
		if !validDNSHost(name) || seen[name] {
			return ErrCertificate
		}
		seen[name] = true
	}
	return nil
}

// CertBody is the live part: one version of a certificate's chain and sealed
// key. Signature binds the cluster, the id and the version to the
// certificate, so a holder cannot be handed an old body under a new version
// or another record's body under this id.
type CertBody struct {
	ID          CertID
	Version     uint64
	Certificate Certificate
	Signature   []byte
}

func bodyBytes(id CertID, version uint64, c Certificate) []byte {
	d := c.Digest()
	b := append([]byte("sfc-certificate-body-1\x00"), c.Cluster[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(id))
	b = binary.BigEndian.AppendUint64(b, version)
	return append(b, d[:]...)
}

// SignBody makes version `version` of the record's certificate. The sealer
// is the node key that sealed c.
func SignBody(id CertID, version uint64, c Certificate, sealer ed25519.PrivateKey) (CertBody, error) {
	if id == 0 || version == 0 || len(sealer) != ed25519.PrivateKeySize || [32]byte(sealer.Public().(ed25519.PublicKey)) != c.Sealer {
		return CertBody{}, refuse(RefuseSig)
	}
	return CertBody{ID: id, Version: version, Certificate: c, Signature: ed25519.Sign(sealer, bodyBytes(id, version, c))}, nil
}

// Authentic says the signature is the signer's own over this id, version and
// certificate, whether or not the signer is trusted now.
func (b CertBody) Authentic() bool {
	signer := b.Certificate.Sealer
	return b.ID != 0 && b.Version != 0 && len(b.Signature) == ed25519.SignatureSize && ed25519.Verify(signer[:], bodyBytes(b.ID, b.Version, b.Certificate), b.Signature)
}

// Verify checks the body against its record: the id, the signer, the
// signature, the certificate itself and the names it must cover. trusted says
// whether a signing key may sign a body now (a voter or the leader of the
// committed view, so a renewal by another node needs no Raft write).
func (b CertBody) Verify(r CertRecord, trusted func(signer [32]byte) bool) error {
	if r.Validate() != nil {
		return refuse(RefuseRecord)
	}
	if b.ID == 0 || b.ID != r.ID || b.Version == 0 {
		return refuse(RefuseID)
	}
	signer := b.Certificate.Sealer
	if trusted == nil || !trusted(signer) {
		return refuse(RefuseSigner)
	}
	if !ed25519.Verify(signer[:], bodyBytes(b.ID, b.Version, b.Certificate), b.Signature) {
		return refuse(RefuseSig)
	}
	if err := b.Certificate.Validate(); err != nil {
		return refuse(RefuseInvalid)
	}
	for _, name := range r.Names {
		if !b.Certificate.Metadata.Covers(name) {
			return refuse(RefuseNames)
		}
	}
	return nil
}

// ErrBodyLimit is a store that holds as many certificates as it may.
var ErrBodyLimit = errors.New("certificate store is full")

var liveBucket = []byte("certificate-live-1")

// LiveStore is one node's copies of certificate bodies, one current version
// per id. It never holds the table in memory and has no secret of its own:
// a sealed key opens only with the voters' key.
type LiveStore struct {
	DB      *storage.DB
	Cluster [32]byte
}

func idKey(id CertID) []byte {
	b := binary.BigEndian.AppendUint64(nil, uint64(id))
	return b
}

// Put keeps b if the record accepts it and it is newer than the copy held.
// It reports whether the copy changed; a body that is not newer is refused as
// RefuseStale (nothing wrong, nothing changed).
func (s LiveStore) Put(r CertRecord, b CertBody, trusted func(signer [32]byte) bool) (bool, error) {
	if s.DB == nil || s.Cluster == ([32]byte{}) {
		return false, ErrCertificate
	}
	if b.Certificate.Cluster != s.Cluster {
		return false, refuse(RefuseCluster)
	}
	if err := b.Verify(r, trusted); err != nil {
		return false, err
	}
	raw, err := json.Marshal(b)
	if err != nil || len(raw) > MaxBodyBytes {
		return false, refuse(RefuseSize)
	}
	err = s.DB.Update(func(tx *bolt.Tx) error {
		bk, err := tx.CreateBucketIfNotExists(liveBucket)
		if err != nil {
			return err
		}
		if old := bk.Get(idKey(b.ID)); old != nil {
			var held CertBody
			if json.Unmarshal(old, &held) == nil && held.Version >= b.Version {
				return refuse(RefuseStale)
			}
		} else if bk.Stats().KeyN >= MaxEntries {
			return refuse(RefuseFull)
		}
		return bk.Put(idKey(b.ID), raw)
	})
	return err == nil, err
}

// Get reads the copy held, or storage.ErrMissing.
func (s LiveStore) Get(id CertID) (CertBody, error) {
	var b CertBody
	if s.DB == nil {
		return b, ErrCertificate
	}
	err := s.DB.View(func(tx *bolt.Tx) error {
		bk := tx.Bucket(liveBucket)
		if bk == nil || bk.Get(idKey(id)) == nil {
			return storage.ErrMissing
		}
		return json.Unmarshal(bk.Get(idKey(id)), &b)
	})
	return b, err
}

// Version is the version held, 0 when none.
func (s LiveStore) Version(id CertID) uint64 {
	b, err := s.Get(id)
	if err != nil {
		return 0
	}
	return b.Version
}

// Delete drops the copy of id (a destroyed record). A missing copy is fine.
func (s LiveStore) Delete(id CertID) error {
	if s.DB == nil {
		return ErrCertificate
	}
	return s.DB.Update(func(tx *bolt.Tx) error {
		bk := tx.Bucket(liveBucket)
		if bk == nil {
			return nil
		}
		return bk.Delete(idKey(id))
	})
}

// IDs lists the ids held, in order, at most MaxEntries.
func (s LiveStore) IDs() ([]CertID, error) {
	var ids []CertID
	if s.DB == nil {
		return nil, ErrCertificate
	}
	err := s.DB.View(func(tx *bolt.Tx) error {
		bk := tx.Bucket(liveBucket)
		if bk == nil {
			return nil
		}
		c := bk.Cursor()
		for k, _ := c.First(); k != nil && len(ids) < MaxEntries; k, _ = c.Next() {
			ids = append(ids, CertID(binary.BigEndian.Uint64(k)))
		}
		return nil
	})
	return ids, err
}

// ErrIncompleteView is a Sweep given a record list that was not read whole.
var ErrIncompleteView = errors.New("certificate records were not read whole")

// Sweep drops every copy whose id the records no longer name and returns the
// ids it dropped. records must be the complete committed list and readErr the
// error of reading it. A failed or partial read drops nothing.
func (s LiveStore) Sweep(records []CertRecord, readErr error) ([]CertID, error) {
	if readErr != nil {
		return nil, errors.Join(ErrIncompleteView, readErr)
	}
	held, err := s.IDs()
	if err != nil {
		return nil, err
	}
	var dropped []CertID
	for _, id := range held {
		if !slices.ContainsFunc(records, func(r CertRecord) bool { return r.ID == id }) {
			if err := s.Delete(id); err != nil {
				return dropped, err
			}
			dropped = append(dropped, id)
		}
	}
	return dropped, nil
}
