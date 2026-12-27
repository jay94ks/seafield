// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
)

// A cluster backup carries the certificate bodies a voter holds, exactly as
// they are stored: the chain and the key still sealed under each certificate's
// data key. Nothing is unsealed to write the backup, so the backup file holds
// no more than the live store does; the data keys come as secret items. After a
// loss of every node they are what lets a certificate that was uploaded (and
// cannot be issued again) come back.

const backupBodiesSchema = 1

// ErrBackupBodies is a certificate section that does not read.
var ErrBackupBodies = errors.New("certificate section of the backup does not read")

type backupBodies struct {
	Schema  uint8
	Cluster [32]byte
	Bodies  []CertBody
}

// EncodeBackupBodies writes the section for bodies, in id order. An empty
// list is an empty section.
func EncodeBackupBodies(cluster [32]byte, bodies []CertBody) ([]byte, error) {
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
	return json.Marshal(backupBodies{Schema: backupBodiesSchema, Cluster: cluster, Bodies: sorted})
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
	if len(section) == 0 {
		return nil, nil
	}
	var b backupBodies
	d := json.NewDecoder(bytes.NewReader(section))
	d.DisallowUnknownFields()
	if err := d.Decode(&b); err != nil || d.More() || b.Schema != backupBodiesSchema || b.Cluster != cluster || len(b.Bodies) == 0 || len(b.Bodies) > MaxEntries {
		return nil, ErrBackupBodies
	}
	seen := map[CertID]bool{}
	for _, body := range b.Bodies {
		raw, err := json.Marshal(body)
		if err != nil || len(raw) > MaxBodyBytes || body.ID == 0 || body.Certificate.Cluster != cluster || seen[body.ID] {
			return nil, ErrBackupBodies
		}
		seen[body.ID] = true
	}
	return b.Bodies, nil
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
// holds the certificate keys.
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
