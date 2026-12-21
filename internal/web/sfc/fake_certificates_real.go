// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

// The certificate store in sfcd's real shape
// (docs/reference/certificate-store.md, unix-sockets.md): `certificates` →
// control.CertificatePage, the protected input WriteCertificate
// (userauth.CertificateInput → a sealed certstore.Certificate receipt), and
// the actions put-certificate {control.CertificatePut}, delete-certificate
// and disable-certificate {control.CertificateSelection}, Expected 0. The
// fake runs sfcd's own certstore.Catalog.
//
// Fake-only:
//   - The catalogue and its domain list are seeded from the fixture
//     (Certificates, Domains).
//   - The receipt is sealed by node-a's fixed key (FixtureKey("node-a")).
//   - Expired certificates are removed on read (sfcd does it from a
//     voter's signed report); that change moves the control/certificates
//     root.
//   - Every change moves the ingress certificate observations to the
//     certificate the store now links for that host, as dynamic loading
//     would.

const fakeCertificateSealer = "node-a"

type certRealState struct {
	cat      certstore.Catalog
	receipts map[string]certReceipt // user/request
	// byRecord and byPrint map a record id to the leaf fingerprint of the
	// body the fake holds for it, and back.
	byRecord map[certstore.CertID]certstore.ID
	byPrint  map[certstore.ID]certstore.CertID
}

// records fills each row's record id. A certificate the fixture seeded has no
// record yet; it gets one from its fingerprint.
func (r certRealState) records(rows []certstore.PublicEntry) []certstore.PublicEntry {
	for i := range rows {
		fp := rows[i].Metadata.ID
		id, ok := r.byPrint[fp]
		if !ok {
			id = certstore.CertID(binary.BigEndian.Uint64(fp[:8]) | 1)
			r.byPrint[fp], r.byRecord[id] = id, fp
		}
		rows[i].Record = id
	}
	return rows
}

type certReceipt struct {
	input [32]byte
	v     certstore.Certificate
}

func (w *world) sealCertificate(user, request string, at int64, chain, key []byte) (certstore.Certificate, error) {
	vk := make([]byte, 32)
	if _, err := rand.Read(vk); err != nil {
		return certstore.Certificate{}, err
	}
	defer clear(vk)
	return certstore.Seal(w.cluster, user, request, at, certstore.Material{Chain: bytes.Clone(chain), Key: bytes.Clone(key)}, vk, FixtureKey(fakeCertificateSealer))
}

// expireRealCertificates removes expired certificates, as the voter report
// does.
func (w *world) expireRealCertificates(now int64) {
	next, removed, err := w.certCatalog().Expire(now)
	if err == nil && len(removed) > 0 {
		w.creal.cat = next
		w.bumpKey(control.CertificatesKey)
		w.loadRealCertificates(now)
	}
}

func validRequestID(s string) bool {
	return s != "" && len(s) <= 128 && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

const fakeCertificatePage = 32

// QueryCertificates: the list (q.After from Next, 32 rows a page,
// conflicting once the catalogue moved) or one certificate with its chain
// (q.ID; a missing ID is an empty page).
func (c *fakeConn) QueryCertificates(ctx context.Context, q control.CertificateQuery) (control.CertificatePage, error) {
	const m = "certificates"
	if !q.Valid() {
		return control.CertificatePage{}, fail(m, CodeInvalid, "query")
	}
	if err := c.adminOnly(ctx, m); err != nil {
		return control.CertificatePage{}, err
	}
	defer c.unlock()
	w := c.f.w
	now := c.f.now().Unix()
	w.expireRealCertificates(now)
	cat := w.certCatalog()
	out := control.CertificatePage{Revision: cat.Revision}
	if q.ID != "" {
		id, ok := certstore.ParseID(q.ID)
		if rec, isRecord := certstore.ParseCertID(q.ID); isRecord {
			id, ok = w.creal.byRecord[rec]
			if !ok {
				return out, nil
			}
		}
		e, ok := cat.Entry(id)
		if !ok {
			return out, nil
		}
		for _, row := range w.creal.records(cat.Public(now)) {
			if row.Metadata.ID == id {
				out.Certificates = []certstore.PublicEntry{row}
			}
		}
		out.Chain = e.Certificate.Chain
		return out, nil
	}
	after := ""
	if q.After != "" {
		revision, tail, ok := strings.Cut(q.After, ":")
		n, e := strconv.ParseUint(revision, 10, 64)
		if !ok || e != nil || n != cat.Revision || strconv.FormatUint(n, 10) != revision {
			return out, fail(m, CodeConflict, "the certificate store changed: read again")
		}
		if _, ok := certstore.ParseID(tail); !ok {
			return out, fail(m, CodeInvalid, "after")
		}
		after = tail
	} else {
		out.ACMEResponder, out.ResponderRevision = cat.ACMEResponder, cat.Revision
	}
	for _, row := range w.creal.records(cat.Public(now)) {
		if row.Metadata.ID.String() <= after {
			continue
		}
		if len(out.Certificates) == fakeCertificatePage {
			out.Next = strconv.FormatUint(cat.Revision, 10) + ":" + out.Certificates[len(out.Certificates)-1].Metadata.ID.String()
			break
		}
		out.Certificates = append(out.Certificates, row)
	}
	return out, nil
}

// WriteCertificate is the protected input (SecretInput mode certificate):
// the chain and key go once to the provider, which checks them, seals the
// key and returns the public receipt. Submit put-certificate with
// {Certificate: receipt}, signed with PrepareRequest(receipt.Request).
// Recover returns the stored receipt of the same request; the same request
// with other input, or a chain already in the store, is a conflict.
func (c *fakeConn) WriteCertificate(ctx context.Context, in userauth.CertificateInput) (certstore.Certificate, error) {
	const m = "certificate-input"
	if !validRequestID(in.Request) ||
		!(in.Recover && in.Chain == nil && in.Key == nil || !in.Recover && len(in.Chain) > 0 && len(in.Chain) <= certstore.MaxChainBytes && len(in.Key) > 0 && len(in.Key) <= certstore.MaxKeyBytes) {
		return certstore.Certificate{}, fail(m, CodeInvalid, "certificate input")
	}
	if err := c.adminOnly(ctx, m); err != nil {
		return certstore.Certificate{}, err
	}
	defer c.unlock()
	w := c.f.w
	user := c.session.User
	key := user + "/" + in.Request
	if in.Recover {
		r, ok := w.creal.receipts[key]
		if !ok {
			return certstore.Certificate{}, fail(m, CodeMissing, "no receipt for this request")
		}
		return r.v, nil
	}
	h := sha256.New()
	for _, b := range [][]byte{in.Chain, in.Key} {
		h.Write([]byte(strconv.Itoa(len(b)) + ":"))
		h.Write(b)
	}
	var digest [32]byte
	copy(digest[:], h.Sum(nil))
	if r, ok := w.creal.receipts[key]; ok {
		if r.input != digest {
			return certstore.Certificate{}, fail(m, CodeConflict, "request ID used with other input")
		}
		return r.v, nil
	}
	now := c.f.now().Unix()
	w.expireRealCertificates(now)
	if in, err := certstore.Inspect(in.Chain, now); err == nil && in.Invalid == "" {
		if _, stored := w.creal.cat.Entry(in.Metadata.ID); stored {
			return certstore.Certificate{}, fail(m, CodeConflict, "the certificate is already in the store")
		}
	}
	v, err := w.sealCertificate(user, in.Request, now, in.Chain, in.Key)
	if err != nil {
		return certstore.Certificate{}, fail(m, CodeInvalid, "chain and key do not match, or the certificate is not valid now")
	}
	w.creal.receipts[key] = certReceipt{input: digest, v: v}
	return v, nil
}

func (c *fakeConn) applyRealCertificate(op UserOperation, actor string) error {
	w := c.f.w
	if !w.admin(actor) {
		return errForbidden
	}
	w.expireRealCertificates(op.At)
	ch := op.Change
	if ch.Expected != 0 && ch.Action != ActionSetACMEResponder {
		return errors.New("expected")
	}
	var err error
	cat := w.certCatalog()
	switch ch.Action {
	case ActionSetACMEResponder:
		var q control.ACMEResponderChange
		if decodePayload(ch.Payload, &q) != nil {
			return errors.New("payload")
		}
		cat, err = cat.SetACMEResponder(q.Address, op.Session.User, ch.Expected, op.At)
	case ActionCreateCertRecord:
		var q control.CertRecordPut
		if decodePayload(ch.Payload, &q) != nil || q.Record.Validate() != nil || q.Record.Creator != op.Session.User || q.Record.Request != op.RequestID {
			return errors.New("payload")
		}
		// The fake keeps the receipt the protected input returned for this
		// request, as the node does until the record commits.
		receipt, ok := w.creal.receipts[op.Session.User+"/"+op.RequestID]
		if !ok || receipt.v.Cluster != w.cluster {
			return errors.New("payload")
		}
		if receipt.v.Sealer != pub32(FixtureKey(fakeCertificateSealer)) {
			return errForbidden
		}
		if cat, err = cat.Put(receipt.v, op.At); err == nil {
			w.creal.byRecord[q.Record.ID] = receipt.v.Metadata.ID
			w.creal.byPrint[receipt.v.Metadata.ID] = q.Record.ID
		}
	case ActionDestroyCertRecord, ActionDisableCertRecord:
		var q control.CertRecordSelection
		if decodePayload(ch.Payload, &q) != nil || q.ID == 0 {
			return errors.New("payload")
		}
		fp, known := w.creal.byRecord[q.ID]
		if !known {
			return errCAS
		}
		if ch.Action == ActionDestroyCertRecord {
			// A record is destroyed whether or not it serves.
			cat, err = cat.DeleteLinked(fp)
			if err == nil {
				delete(w.creal.byRecord, q.ID)
				delete(w.creal.byPrint, fp)
			}
		} else {
			cat, err = cat.Disable(fp, op.Session.User, op.At)
		}
	default:
		return errors.New("action")
	}
	if err != nil {
		return errCAS // sfcd: every catalogue refusal is ConditionFailed
	}
	w.creal.cat = cat
	w.loadRealCertificates(op.At)
	return nil
}
