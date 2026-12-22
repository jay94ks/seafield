// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
)

// A cluster backup carries the certificate bodies a voter holds, exactly as
// they are stored: the chain and the key still sealed under the cluster's
// master key. Nothing is unsealed to write the backup, so the backup file
// holds no more than the live store does. After a loss of every node they
// are what lets a certificate that was uploaded (and cannot be issued again)
// come back.

const backupBodiesSchema = 1

// ErrBackupBodies is a certificate section that does not read.
var ErrBackupBodies = errors.New("certificate section of the backup does not read")

type backupBodies struct {
	Schema  uint8
	Cluster [32]byte
	Bodies  []CertBody
	// Keys carries the data key of each certificate, sealed under a key derived
	// from the backup's master key (SealBackupKey). It is how a restore gets the
	// keys back until the backup is sealed to the admin key instead of a master.
	Keys []BackupKey `json:",omitempty"`
}

// BackupKey is one certificate data key, sealed for the backup.
type BackupKey struct {
	ID     ID
	Sealed []byte
}

// EncodeBackupBodies writes the section for bodies, in id order. An empty
// list is an empty section.
func EncodeBackupBodies(cluster [32]byte, bodies []CertBody) ([]byte, error) {
	return EncodeBackup(cluster, bodies, nil)
}

// EncodeBackup is EncodeBackupBodies with the sealed data keys.
func EncodeBackup(cluster [32]byte, bodies []CertBody, keys []BackupKey) ([]byte, error) {
	if len(bodies) == 0 {
		return nil, nil
	}
	if len(bodies) > MaxEntries {
		return nil, ErrBackupBodies
	}
	sorted := slices.Clone(bodies)
	slices.SortFunc(sorted, func(a, b CertBody) int { return int(compareIDs(a.ID, b.ID)) })
	for i, b := range sorted {
		if b.ID == 0 || b.Certificate.Cluster != cluster || (i > 0 && sorted[i-1].ID == b.ID) {
			return nil, ErrBackupBodies
		}
	}
	sortedKeys := slices.Clone(keys)
	slices.SortFunc(sortedKeys, func(a, b BackupKey) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return json.Marshal(backupBodies{Schema: backupBodiesSchema, Cluster: cluster, Bodies: sorted, Keys: sortedKeys})
}

func compareIDs(a, b CertID) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// BackupDigest is the digest the manifest states for a section.
func BackupDigest(section []byte) [32]byte { return sha256.Sum256(section) }

// DecodeBackupBodies reads a section strictly: this cluster's, no unknown
// field, no duplicate id, no more than a store may hold.
func DecodeBackupBodies(cluster [32]byte, section []byte) ([]CertBody, error) {
	bodies, _, err := DecodeBackup(cluster, section)
	return bodies, err
}

// DecodeBackup is DecodeBackupBodies with the sealed data keys.
func DecodeBackup(cluster [32]byte, section []byte) ([]CertBody, []BackupKey, error) {
	if len(section) == 0 {
		return nil, nil, nil
	}
	var b backupBodies
	d := json.NewDecoder(bytes.NewReader(section))
	d.DisallowUnknownFields()
	if err := d.Decode(&b); err != nil || d.More() || b.Schema != backupBodiesSchema || b.Cluster != cluster || len(b.Bodies) == 0 || len(b.Bodies) > MaxEntries || len(b.Keys) > MaxEntries {
		return nil, nil, ErrBackupBodies
	}
	seen := map[CertID]bool{}
	for _, body := range b.Bodies {
		raw, err := json.Marshal(body)
		if err != nil || len(raw) > MaxBodyBytes || body.ID == 0 || body.Certificate.Cluster != cluster || seen[body.ID] {
			return nil, nil, ErrBackupBodies
		}
		seen[body.ID] = true
	}
	return b.Bodies, b.Keys, nil
}

// Backup is the bodies held for records, still sealed. A record whose body
// this node does not hold is left out: it is reported by the count of those.
func (s LiveStore) Backup(records []CertRecord) (bodies []CertBody, missing int, err error) {
	for _, r := range records {
		b, err := s.Get(r.ID)
		if err != nil {
			missing++
			continue
		}
		bodies = append(bodies, b)
	}
	return bodies, missing, nil
}

// BodyRefusal is one body of a backup that was not put back, and why.
type BodyRefusal struct {
	ID     CertID
	Reason string
}

// Restore puts the backup's bodies back into the store. Each is kept only if
// the record accepts it (the same check as any body), so a body of a record
// the restored state no longer has, or one a record does not name, is
// refused, and each refusal says which id and why. trusted says which
// signers a body may carry: after a restore these are the backed-up
// cluster's own nodes, which the new voter re-signs the bodies for once it
// holds the master key.
func (s LiveStore) Restore(records []CertRecord, bodies []CertBody, trusted func(signer [32]byte) bool) (kept int, refused []BodyRefusal) {
	for _, b := range bodies {
		i := slices.IndexFunc(records, func(r CertRecord) bool { return r.ID == b.ID })
		if i < 0 {
			refused = append(refused, BodyRefusal{ID: b.ID, Reason: "the restored state has no such record"})
			continue
		}
		_, err := s.Put(records[i], b, trusted)
		var r *Refusal
		switch {
		case err == nil, errors.As(err, &r) && r.Reason == RefuseStale:
			kept++
		case errors.As(err, &r):
			refused = append(refused, BodyRefusal{ID: b.ID, Reason: r.Reason})
		default:
			refused = append(refused, BodyRefusal{ID: b.ID, Reason: err.Error()})
		}
	}
	return kept, refused
}

// backupKeyInfo separates the backup's key sealing from the master's other uses.
const backupKeyInfo = "sfc-certificate-backup-key-1"

// SealBackupKey seals the data key of certificate id under a key derived from
// the master key, for the backup. The id is the AAD.
func SealBackupKey(master []byte, id ID, key []byte) ([]byte, error) {
	if len(master) != 32 || len(key) != 32 {
		return nil, ErrCertificate
	}
	wrap, err := hkdf.Key(sha256.New, master, id[:], backupKeyInfo, 32)
	if err != nil {
		return nil, err
	}
	defer clear(wrap)
	block, err := aes.NewCipher(wrap)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// The nonce is derived from the wrapping key, the id and the data key, so two
	// backups of the same state carry the same bytes (the section is compared by
	// digest) while a nonce is never used for two different keys.
	mac := hmac.New(sha256.New, wrap)
	mac.Write([]byte("nonce"))
	mac.Write(id[:])
	mac.Write(key)
	nonce := mac.Sum(nil)[:gcm.NonceSize()]
	return gcm.Seal(nonce, nonce, key, id[:]), nil
}

// OpenBackupKey opens a key sealed by SealBackupKey. The caller clears it.
func OpenBackupKey(master []byte, id ID, sealed []byte) ([]byte, error) {
	if len(master) != 32 {
		return nil, ErrCertificate
	}
	wrap, err := hkdf.Key(sha256.New, master, id[:], backupKeyInfo, 32)
	if err != nil {
		return nil, err
	}
	defer clear(wrap)
	block, err := aes.NewCipher(wrap)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(sealed) < gcm.NonceSize()+gcm.Overhead() {
		return nil, ErrCertificate
	}
	key, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], id[:])
	if err != nil || len(key) != 32 {
		clear(key)
		return nil, ErrCertificate
	}
	return key, nil
}
