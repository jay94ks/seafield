// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The list is made of records: a record whose body this node holds shows the
// certificate facts and its chain; one it does not hold shows the record alone;
// the id of a record, its leaf fingerprint and an adopted certificate's old
// fingerprint all find the same row; and only a system admin reads.
func TestCertificatePageListsRecordsAndFindsThemByEveryID(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("admin", "create-cert-record", 0, CertRecordPut{nextRecord(f, 5, "admin", "shop.example")}, state.Applied)
	adopted := certstore.CertRecord{ID: 6, Names: []string{"old.example"}, Source: certstore.SourceAdopted, Creator: "admin", CreatedRevision: 1, Adopted: &certstore.CertAdopted{OldID: certstore.ID{7}}}
	if b, err := f.p.CertRecords(f.s); err != nil || len(b.Records) != 1 {
		t.Fatalf("book %+v %v", b, err)
	}
	fp := certstore.ID{1, 2, 3}
	held := func(r certstore.CertRecord) (certstore.CertBody, bool) {
		if r.ID != 5 {
			return certstore.CertBody{}, false
		}
		return certstore.CertBody{ID: 5, Version: 1, Certificate: certstore.Certificate{Cluster: f.p.Cluster, Chain: []byte("CHAIN"), Metadata: certstore.Metadata{ID: fp, Hosts: []string{"shop.example"}, Algorithm: "ecdsa-p256", NotBefore: 1, NotAfter: 100}}}, true
	}
	admin := f.sessions["admin"]
	page, err := f.p.CertificatePage(f.s, admin, 3, CertificateQuery{}, held)
	if err != nil || len(page.Certificates) != 1 || page.Certificates[0].Record != 5 || page.Certificates[0].Metadata.ID != fp {
		t.Fatalf("page %+v %v", page, err)
	}
	for _, id := range []string{certstore.CertID(5).String(), fp.String()} {
		one, err := f.p.CertificatePage(f.s, admin, 3, CertificateQuery{ID: id}, held)
		if err != nil || len(one.Certificates) != 1 || one.Certificates[0].Record != 5 || string(one.Chain) != "CHAIN" {
			t.Fatalf("id %s: %+v %v", id, one, err)
		}
	}
	// A node that holds nothing still lists the record.
	none, err := f.p.CertificatePage(f.s, admin, 3, CertificateQuery{}, nil)
	if err != nil || len(none.Certificates) != 1 || none.Certificates[0].State != certstore.StateNoBody {
		t.Fatalf("bodyless page %+v %v", none, err)
	}
	// The old fingerprint of an adopted record finds it.
	book, _ := f.p.CertRecords(f.s)
	book.Records = append(book.Records, adopted)
	if r, ok := book.ByOldID(certstore.ID{7}); !ok || r.ID != 6 {
		t.Fatal("old id does not resolve")
	}
	if miss, err := f.p.CertificatePage(f.s, admin, 3, CertificateQuery{ID: certstore.CertID(77).String()}, held); err != nil || len(miss.Certificates) != 0 {
		t.Fatalf("a missing id is an empty page: %+v %v", miss, err)
	}
	if _, err = f.p.CertificatePage(f.s, f.sessions["manager"], 3, CertificateQuery{}, held); err == nil {
		t.Fatal("a tenant manager read the certificates")
	}
}
