// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"encoding/json"
	"math"
	"slices"
)

// RecordBook is what Raft keeps of the certificates: the fixed facts of each
// (CertRecord) and nothing that changes with a renewal. Which record serves a
// host is decided by its order here; whether it serves is each node's own
// fact (Serving).
type RecordBook struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Records  []CertRecord `json:",omitempty"`
}

// NewRecordBook is the empty book of a cluster.
func NewRecordBook(cluster [32]byte) RecordBook { return RecordBook{Schema: 3, Cluster: cluster} }

// Validate checks the whole book: records valid, sorted by id, none twice.
func (b RecordBook) Validate() error {
	if b.Schema != 3 || b.Cluster == ([32]byte{}) || len(b.Records) > MaxEntries {
		return ErrCertificate
	}
	for i, r := range b.Records {
		if r.Validate() != nil || r.CreatedRevision == 0 || r.CreatedRevision > b.Revision || (r.DisabledAt == 0) != (r.DisabledBy == "") || r.DisabledAt < 0 || len(r.DisabledBy) > 128 || i > 0 && b.Records[i-1].ID >= r.ID {
			return ErrCertificate
		}
		if old := r.Adopted; old != nil {
			// An old fingerprint resolves to one record.
			for _, other := range b.Records[:i] {
				if other.Adopted != nil && other.Adopted.OldID == old.OldID {
					return ErrCertificate
				}
			}
		}
	}
	return nil
}

// Own is a copy the caller may change.
func (b RecordBook) Own() RecordBook {
	raw, _ := json.Marshal(b)
	var own RecordBook
	_ = json.Unmarshal(raw, &own)
	return own
}

func (b RecordBook) index(id CertID) int {
	i, ok := slices.BinarySearchFunc(b.Records, id, func(r CertRecord, id CertID) int {
		switch {
		case r.ID < id:
			return -1
		case r.ID > id:
			return 1
		}
		return 0
	})
	if !ok {
		return -1
	}
	return i
}

// Record is the record with id.
func (b RecordBook) Record(id CertID) (CertRecord, bool) {
	i := b.index(id)
	if i < 0 {
		return CertRecord{}, false
	}
	return b.Own().Records[i], true
}

// ByOldID is the record that adopted the certificate an old cluster knew by
// the leaf fingerprint old, so the old fingerprint keeps resolving.
func (b RecordBook) ByOldID(old ID) (CertRecord, bool) {
	for _, r := range b.Records {
		if r.Adopted != nil && r.Adopted.OldID == old {
			return b.Own().Records[b.index(r.ID)], true
		}
	}
	return CertRecord{}, false
}

// All returns a copy of the records in id order.
func (b RecordBook) All() []CertRecord { return b.Own().Records }

func (b RecordBook) bump(next RecordBook) (RecordBook, error) {
	if next.Revision == math.MaxUint64 {
		return b, ErrConflict
	}
	next.Revision++
	if next.Validate() != nil {
		return b, ErrCertificate
	}
	return next, nil
}

// Put adds a record. Its id must be new; the book sets CreatedRevision (the
// revision the add commits at), so Raft's order is the order of creation.
func (b RecordBook) Put(r CertRecord) (RecordBook, error) {
	if b.Validate() != nil || r.Validate() != nil || r.CreatedRevision != 0 {
		return b, ErrCertificate
	}
	// Only an adopted record may arrive disabled (the old cluster had it
	// switched off): it is kept and does not serve. Any other record starts
	// enabled.
	if r.Source == SourceAdopted && r.Disabled() {
		if r.DisabledBy == "" || len(r.DisabledBy) > 128 {
			return b, ErrCertificate
		}
	} else if r.DisabledAt != 0 || r.DisabledBy != "" {
		return b, ErrCertificate
	}
	if b.index(r.ID) >= 0 || len(b.Records) >= MaxEntries {
		return b, ErrConflict
	}
	if r.Adopted != nil {
		if _, taken := b.ByOldID(r.Adopted.OldID); taken {
			return b, ErrConflict
		}
	}
	next := b.Own()
	r.CreatedRevision = next.Revision + 1
	next.Records = append(next.Records, r)
	slices.SortFunc(next.Records, func(x, y CertRecord) int {
		switch {
		case x.ID < y.ID:
			return -1
		case x.ID > y.ID:
			return 1
		}
		return 0
	})
	return b.bump(next)
}

// Disable marks a record: it never serves again. Disabling twice is a conflict.
func (b RecordBook) Disable(id CertID, user string, at int64) (RecordBook, error) {
	i := b.index(id)
	if b.Validate() != nil || i < 0 || b.Records[i].Disabled() || user == "" || len(user) > 128 || at <= 0 {
		return b, ErrConflict
	}
	next := b.Own()
	next.Records[i].DisabledBy, next.Records[i].DisabledAt = user, at
	return b.bump(next)
}

// Destroy removes a record, whatever it serves: its hosts move to the next
// record in Raft order, or have none. Holders drop the body when they see
// the record gone.
func (b RecordBook) Destroy(id CertID) (RecordBook, error) {
	i := b.index(id)
	if b.Validate() != nil || i < 0 {
		return b, ErrConflict
	}
	next := b.Own()
	next.Records = slices.Delete(next.Records, i, i+1)
	if len(next.Records) == 0 {
		next.Records = nil
	}
	return b.bump(next)
}
