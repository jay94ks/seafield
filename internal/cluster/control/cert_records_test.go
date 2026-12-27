// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// record is the record the next change of the fixture will sign: its
// Request is that change's request id.
func nextRecord(f *nodeStorageFixture, id certstore.CertID, user string, names ...string) certstore.CertRecord {
	return certstore.CertRecord{ID: id, Names: names, Source: certstore.SourceUpload, Creator: user, Request: fmt.Sprintf("user-%d", f.next+1)}
}

func TestCertRecordsAreSystemAdminOnlyAndKeepOnlyFixedFacts(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("manager", "create-cert-record", 0, CertRecordPut{nextRecord(f, 9, "manager", "shop.example")}, state.Forbidden)
	f.apply("admin", "create-cert-record", 1, CertRecordPut{nextRecord(f, 9, "admin", "shop.example")}, state.Invalid)
	// The creator and the request must be the signed change's own.
	other := nextRecord(f, 9, "someone", "shop.example")
	f.apply("admin", "create-cert-record", 0, CertRecordPut{other}, state.Invalid)
	wrongRequest := nextRecord(f, 9, "admin", "shop.example")
	wrongRequest.Request = "user-0"
	f.apply("admin", "create-cert-record", 0, CertRecordPut{wrongRequest}, state.Invalid)
	// The book, not the caller, says when a record was created.
	early := nextRecord(f, 9, "admin", "shop.example")
	early.CreatedRevision = 1
	f.apply("admin", "create-cert-record", 0, CertRecordPut{early}, state.NotMet)

	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 9, "admin", "shop.example")}, state.Applied)
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 9, "admin", "other.example")}, state.NotMet) // the id is used
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 3, "admin", "other.example")}, state.Applied)
	b, err := f.p.CertRecords(f.s)
	if err != nil || len(b.Records) != 2 || b.Records[0].ID != 3 || b.Records[1].ID != 9 || b.Records[0].CreatedRevision != 2 || b.Records[1].CreatedRevision != 1 || b.Revision != 2 {
		t.Fatalf("book %+v err %v", b, err)
	}

	f.apply("manager", "disable-cert-record", 0, CertRecordSelection{9}, state.Forbidden)
	f.apply("admin", "disable-cert-record", 0, CertRecordSelection{9}, state.Applied)
	f.apply("admin", "disable-cert-record", 0, CertRecordSelection{9}, state.NotMet)
	f.apply("admin", "disable-cert-record", 0, CertRecordSelection{77}, state.NotMet)
	f.apply("admin", "disable-cert-record", 0, CertRecordSelection{0}, state.Invalid)
	// A record is destroyed whether or not it was disabled or serves.
	f.apply("admin", "destroy-cert-record", 0, CertRecordSelection{3}, state.Applied)
	f.apply("admin", "destroy-cert-record", 0, CertRecordSelection{3}, state.NotMet)
	b, _ = f.p.CertRecords(f.s)
	if len(b.Records) != 1 || b.Records[0].ID != 9 || !b.Records[0].Disabled() || b.Revision != 4 {
		t.Fatalf("book %+v", b)
	}
}

// An adopted record keeps the old fingerprint resolving to it; a second
// adoption of the same old certificate is refused.
func TestCertRecordsAdoptedKeepsTheOldFingerprint(t *testing.T) {
	f := newNodeStorageFixture(t)
	old := certstore.ID{7}
	adopt := func(id certstore.CertID) certstore.CertRecord {
		r := nextRecord(f, id, "admin", "shop.example")
		r.Source, r.Adopted = certstore.SourceAdopted, &certstore.CertAdopted{OldID: old, OldRevision: 4}
		return r
	}
	f.apply("admin", "create-cert-record", 0, CertRecordPut{adopt(5)}, state.Applied)
	f.apply("admin", "create-cert-record", 0, CertRecordPut{adopt(6)}, state.NotMet)
	b, _ := f.p.CertRecords(f.s)
	if r, ok := b.ByOldID(old); !ok || r.ID != 5 {
		t.Fatal("old fingerprint does not resolve", r, ok)
	}
}

// The importer reads what was adopted of the certificates: the old fingerprint,
// the digest of the export item and the record's own ID. A record that was not
// adopted is not listed.
func TestAdoptedCertificatesListsOnlyTheAdoptedRecords(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 4, "admin", "plain.example")}, state.Applied)
	old := certstore.ID{7}
	r := nextRecord(f, 5, "admin", "shop.example")
	r.Source, r.Adopted = certstore.SourceAdopted, &certstore.CertAdopted{OldID: old, ExportDigest: [32]byte{9}, OldRevision: 4}
	f.apply("admin", "create-cert-record", 0, CertRecordPut{r}, state.Applied)
	got, err := f.p.Adopted(f.s, "certs")
	if err != nil || len(got) != 1 {
		t.Fatalf("adopted = %v, %v", got, err)
	}
	item, ok := got[old.String()]
	if !ok || item.NewID != certstore.CertID(5).String() || item.Digest != hex.EncodeToString(append([]byte{9}, make([]byte, 31)...)) {
		t.Fatalf("item = %+v", item)
	}
}
