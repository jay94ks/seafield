// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"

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
	if cmd.Key == CertRecordsKey && cmd.Kind == state.ModuleReport {
		return p.reduceCertificateExpiry(s, cmd)
	}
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
	Key:         CertRecordsKey,
	Actions:     []string{"create-cert-record", "disable-cert-record", "destroy-cert-record"},
	Authorize:   catalogScope(Policy.authorizeCertificate),
	AdmitReport: Policy.admitCertRecordsReport,
	ReportOnly:  true,
	Reduce:      Policy.reduceCertRecords,
}

// CertificateExpiryReport is a voter's signed report that these records'
// certificates have expired (the bodies are live data, so only a node that
// holds them can say). It destroys the records it lists, and only those.
type CertificateExpiryReport struct {
	Schema              uint8
	Cluster, Reporter   [32]byte
	RootRevision, Epoch uint64
	At                  uint64
	IDs                 []certstore.CertID
	Signature           []byte
}

// MaxCertificateExpiryIDs bounds one report.
const MaxCertificateExpiryIDs = 64

func CertificateExpiryBytes(r CertificateExpiryReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-certificate-expiry-2\x00"), raw...)
}

func (r CertificateExpiryReport) Command() (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Reporter[:]), Epoch: r.Epoch, Key: CertRecordsKey, Expected: r.RootRevision, Value: string(raw)}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

// ExpiryRefusal is why a certificate expiry report is not accepted: the one
// condition that failed, with the expected and the reported numbers where
// they are numbers. It is an ErrCatalog for callers that only test the class.
type ExpiryRefusal struct{ Reason string }

func (e ExpiryRefusal) Error() string        { return e.Reason }
func (e ExpiryRefusal) Is(target error) bool { return target == ErrCatalog }

func expiryRefused(format string, args ...any) error {
	return ExpiryRefusal{Reason: fmt.Sprintf(format, args...)}
}

func (p Policy) certificateExpiry(s state.State, cmd state.Command) (CertificateExpiryReport, error) {
	var r CertificateExpiryReport
	switch {
	case cmd.Key != CertRecordsKey || cmd.Kind != state.ModuleReport:
		return r, expiryRefused("the report is not a module report on the certificate records book")
	case canonical([]byte(cmd.Value), &r) != nil:
		return r, expiryRefused("the report body does not decode")
	case r.Schema != 1:
		return r, expiryRefused("report schema %d, expected 1", r.Schema)
	case r.Cluster != p.Cluster:
		return r, expiryRefused("the report is for another cluster")
	case r.Epoch != s.ModuleEpoch():
		return r, expiryRefused("module epoch %d reported, %d now", r.Epoch, s.ModuleEpoch())
	case r.RootRevision != s.Object(CertRecordsKey).Revision:
		return r, expiryRefused("certificate records revision %d reported, %d now (another report or change came first)", r.RootRevision, s.Object(CertRecordsKey).Revision)
	case r.At == 0 || r.At > math.MaxInt64:
		return r, expiryRefused("the report time %d is out of range", r.At)
	case len(r.IDs) == 0 || len(r.IDs) > MaxCertificateExpiryIDs:
		return r, expiryRefused("the report lists %d certificates, expected 1 to %d", len(r.IDs), MaxCertificateExpiryIDs)
	case !ed25519.Verify(r.Reporter[:], CertificateExpiryBytes(r), r.Signature):
		return r, expiryRefused("the report signature does not verify")
	}
	want, err := r.Command()
	if err != nil || want != cmd {
		return r, expiryRefused("the report command does not match its body")
	}
	current, pe := p.Current(s)
	if pe != nil {
		return r, expiryRefused("the current trust root cannot be read: %v", pe)
	}
	if !current.Issuer(r.Reporter).Enabled {
		return r, expiryRefused("the reporter is not an enabled issuer")
	}
	members, err := p.Members(s)
	if err != nil {
		return r, expiryRefused("the member list cannot be read: %v", err)
	}
	if !members.VoterKey(r.Reporter) {
		return r, expiryRefused("the reporter is not a voter")
	}
	return r, nil
}

// ExplainCertificateExpiry says why the committed state would not take the
// report (nil when it would): the voter checks its own view with it before
// sending, and the leader logs the same reason when it refuses.
func (p Policy) ExplainCertificateExpiry(s state.State, r CertificateExpiryReport) error {
	cmd, err := r.Command()
	if err != nil {
		return expiryRefused("the report cannot be encoded")
	}
	_, err = p.certificateExpiry(s, cmd)
	return err
}

func (p Policy) ResolveCertificateExpiry(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	var r CertificateExpiryReport
	if canonical(raw, &r) != nil {
		return state.Command{}, expiryRefused("the report body does not decode")
	}
	if r.Reporter != caller {
		return state.Command{}, expiryRefused("the report names a reporter other than the node that sent it")
	}
	cmd, err := r.Command()
	if err == nil {
		_, err = p.certificateExpiry(s, cmd)
	}
	return cmd, err
}

func (p Policy) reduceCertificateExpiry(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	r, err := p.certificateExpiry(s, cmd)
	if err != nil {
		return nil, state.Forbidden
	}
	b, err := p.CertRecords(s)
	if err != nil {
		return nil, state.Invalid
	}
	n := 0
	for _, id := range r.IDs {
		if _, found := b.Record(id); !found {
			continue
		}
		if b, err = b.Destroy(id); err != nil {
			return nil, state.Invalid
		}
		n++
	}
	if n == 0 {
		return state.Refuse("none of the certificates is in the book any more")
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, CertRecordsKey, p.Cluster, p.TrustRoot, b.Revision, raw)
}

// admitCertRecordsReport admits a node report on CertRecordsKey before it is proposed.
func (p Policy) admitCertRecordsReport(s state.State, cmd state.Command) error {
	_, err := p.certificateExpiry(s, cmd)
	return err
}
