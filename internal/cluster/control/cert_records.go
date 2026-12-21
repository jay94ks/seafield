// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// CertRecordsKey is the book of the fixed facts of the certificates (0.2):
// a 64-bit id, the names, where it came from, who made it, whether it was
// disabled. The chain and the sealed key are live data hung off the id
// (certstore.LiveStore), so a renewal writes nothing here.
const CertRecordsKey = "control/cert-records"

// CertRecordPut is the payload of create-cert-record. The record's
// CreatedRevision is set by the book, not by the caller.
type CertRecordPut struct{ Record certstore.CertRecord }

// NewCertRecordPut is the create-cert-record payload for an upload whose
// receipt the sealing node returned: a 64-bit id derived from the creator and the request, the names the
// chain answers, the user and request the receipt was made for. source is
// certstore.SourceUpload or SourceACME. A chain with more names than a record
// holds is refused (certstore.ErrCertificate).
func NewCertRecordPut(receipt certstore.Certificate, source string) (CertRecordPut, error) {
	names := receipt.Metadata.Hosts
	if len(names) == 0 || len(names) > certstore.MaxNames || receipt.Metadata.UploadedBy == "" || receipt.Request == "" {
		return CertRecordPut{}, certstore.ErrCertificate
	}
	// The id follows from the creator and the request, so the same receipt
	// always makes the same operation: a resend after a lost reply is the same
	// record (refused as used), never a second one.
	sum := sha256.Sum256([]byte("sfc-cert-record-id\x00" + receipt.Metadata.UploadedBy + "\x00" + receipt.Request))
	id := certstore.CertID(binary.BigEndian.Uint64(sum[:8]))
	if id == 0 {
		id = 1
	}
	r := certstore.CertRecord{ID: id, Names: append([]string(nil), names...), Source: source, Creator: receipt.Metadata.UploadedBy, Request: receipt.Request}
	if err := r.Validate(); err != nil {
		return CertRecordPut{}, err
	}
	return CertRecordPut{Record: r}, nil
}

// CertRecordSelection is the payload of disable-cert-record and
// destroy-cert-record.
type CertRecordSelection struct{ ID certstore.CertID }

// CertRecords reads the book; an empty one when nothing was written yet.
func (p Policy) CertRecords(s state.State) (certstore.RecordBook, error) {
	b := certstore.NewRecordBook(p.Cluster)
	raw, revision, err := readCheckpoint(s, CertRecordsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return b, err
	}
	if raw == nil {
		return b, nil
	}
	if canonical(raw, &b) != nil || b.Cluster != p.Cluster || b.Revision != revision || b.Validate() != nil {
		return b, ErrCatalog
	}
	return b, nil
}

func (p Policy) reduceCertRecords(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Key != CertRecordsKey || cmd.Kind != state.Module {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || p.authorizeCertificate(users, op) != nil {
		return nil, state.Forbidden
	}
	b, err := p.CertRecords(s)
	if err != nil {
		return nil, state.Invalid
	}
	switch op.Change.Action {
	case "create-cert-record":
		var q CertRecordPut
		if canonical(op.Change.Payload, &q) != nil || op.Change.Expected != 0 || q.Record.Creator != op.Session.User || q.Record.Request != op.RequestID {
			return nil, state.Invalid
		}
		if b, err = b.Put(q.Record); err != nil {
			if errors.Is(err, certstore.ErrConflict) {
				return state.Refuse("the certificate id or its old fingerprint is already used, or the book is full")
			}
			return state.Refuse("the certificate record cannot be stored")
		}
	case "disable-cert-record", "destroy-cert-record":
		var q CertRecordSelection
		if canonical(op.Change.Payload, &q) != nil || op.Change.Expected != 0 || q.ID == 0 {
			return nil, state.Invalid
		}
		rec, found := b.Record(q.ID)
		switch {
		case !found:
			return state.Refuse("there is no such certificate record")
		case op.Change.Action == "destroy-cert-record":
			b, err = b.Destroy(q.ID)
		case rec.Disabled():
			return state.Refuse("the certificate record is already disabled")
		default:
			b, err = b.Disable(q.ID, op.Session.User, op.At)
		}
		if err != nil {
			return state.Refuse("the certificate record cannot be changed")
		}
	default:
		return nil, state.Invalid
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, CertRecordsKey, p.Cluster, p.TrustRoot, b.Revision, raw)
}

// certRecordsBook is the CertRecordsKey book (books.go).
var certRecordsBook = Book{
	Key:       CertRecordsKey,
	Actions:   []string{"create-cert-record", "disable-cert-record", "destroy-cert-record"},
	Authorize: catalogScope(Policy.authorizeCertificate),
	Reduce:    Policy.reduceCertRecords,
}
