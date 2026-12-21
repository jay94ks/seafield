// SPDX-License-Identifier: Apache-2.0

package certstore

import "slices"

// StateNoBody is the state of a record whose body this node does not hold
// (yet): its facts are known, its certificate is not.
const StateNoBody = "no-body"

// CertificateBodies gives the body a node holds of a record, if any.
type CertificateBodies = func(CertRecord) (CertBody, bool)

// Rows are the list rows of a record book, in record id order. A row takes
// its certificate facts from the body body() gives; a record without one
// still has a row, from the record alone. Links are computed here from the
// bodies held and the registered domains, never stored.
func Rows(book RecordBook, body CertificateBodies, domains []string, at int64) []PublicEntry {
	cat := New(book.Cluster).WithDomains(domains)
	byFingerprint := map[ID]CertID{}
	held := map[CertID]bool{}
	for _, r := range book.Records {
		b, ok := body(r)
		if !ok || b.ID != r.ID {
			continue
		}
		held[r.ID] = true
		byFingerprint[b.Certificate.Metadata.ID] = r.ID
		cat.Certificates = append(cat.Certificates, Entry{Certificate: b.Certificate, DisabledBy: r.DisabledBy, DisabledAt: r.DisabledAt})
	}
	public := map[CertID]PublicEntry{}
	for _, row := range cat.Public(at) {
		if id, ok := byFingerprint[row.Metadata.ID]; ok {
			row.Record = id
			public[id] = row
		}
	}
	out := make([]PublicEntry, 0, len(book.Records))
	for _, r := range book.Records {
		if row, ok := public[r.ID]; ok {
			out = append(out, row)
			continue
		}
		row := PublicEntry{Record: r.ID, State: StateNoBody, DisabledBy: r.DisabledBy, DisabledAt: r.DisabledAt}
		row.Metadata.Hosts = slices.Clone(r.Names)
		row.Metadata.UploadedBy = r.Creator
		if r.Adopted != nil {
			row.Metadata.ID = r.Adopted.OldID
		}
		out = append(out, row)
	}
	return out
}

// Duplicate reports whether the certificate with leaf fingerprint fp is
// already one of the book's: an adopted record's old fingerprint, or the leaf
// of a body body() gives. A node holds the bodies it holds, so the answer is
// as complete as the node's; the leader and the voters hold every one.
func Duplicate(book RecordBook, body CertificateBodies, fp ID) bool {
	if _, ok := book.ByOldID(fp); ok {
		return true
	}
	for _, r := range book.Records {
		if b, ok := body(r); ok && b.ID == r.ID && b.Certificate.Metadata.ID == fp {
			return true
		}
	}
	return false
}
