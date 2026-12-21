// SPDX-License-Identifier: Apache-2.0

package certstore

import "testing"

func TestRowsAreOnePerRecordAndNeverStoreLinks(t *testing.T) {
	cl := [32]byte{1}
	a := CertRecord{ID: 1, Names: []string{"a.example.com"}, Creator: "u", CreatedRevision: 1}
	b := CertRecord{ID: 2, Names: []string{"b.example.com"}, Creator: "u", CreatedRevision: 1, Adopted: &CertAdopted{OldID: ID{9}}}
	book := RecordBook{Schema: 3, Cluster: cl, Revision: 1, Records: []CertRecord{a, b}}
	var fp ID
	fp[0] = 7
	body := CertBody{ID: 1, Version: 1, Certificate: Certificate{Cluster: cl, Metadata: Metadata{ID: fp, Hosts: []string{"a.example.com"}, Algorithm: "ecdsa-p256", NotBefore: 10, NotAfter: 1000}}}
	rows := Rows(book, func(r CertRecord) (CertBody, bool) { return body, r.ID == 1 }, []string{"example.com"}, 100)
	if len(rows) != 2 || rows[0].Record != 1 || rows[1].Record != 2 {
		t.Fatalf("rows %+v", rows)
	}
	if rows[0].State != StateLinked || len(rows[0].Links) != 1 || rows[0].Metadata.ID != fp {
		t.Fatalf("held row %+v", rows[0])
	}
	if rows[1].State != StateNoBody || rows[1].Metadata.ID != (ID{9}) || len(rows[1].Links) != 0 {
		t.Fatalf("bodyless row %+v", rows[1])
	}
}

func TestDuplicateKnowsHeldLeavesAndOldFingerprints(t *testing.T) {
	var fp ID
	fp[0] = 7
	book := RecordBook{Schema: 3, Cluster: [32]byte{1}, Revision: 1, Records: []CertRecord{{ID: 1, CreatedRevision: 1}, {ID: 2, CreatedRevision: 1, Adopted: &CertAdopted{OldID: ID{9}}}}}
	body := func(r CertRecord) (CertBody, bool) {
		return CertBody{ID: r.ID, Certificate: Certificate{Metadata: Metadata{ID: fp}}}, r.ID == 1
	}
	none := func(CertRecord) (CertBody, bool) { return CertBody{}, false }
	if !Duplicate(book, body, fp) || !Duplicate(book, none, ID{9}) {
		t.Fatal("a held leaf or an old fingerprint was not a duplicate")
	}
	if Duplicate(book, body, ID{8}) || Duplicate(book, none, fp) {
		t.Fatal("an unknown fingerprint was a duplicate")
	}
}

func TestACMEResponderBookIsACASOfOneAddress(t *testing.T) {
	b := NewACMEResponderBook([32]byte{1})
	b, err := b.Set("10.0.0.5:8402", "admin", 0, 5)
	if err != nil || b.Revision != 1 || b.Responder == nil || b.Responder.Address != "10.0.0.5:8402" {
		t.Fatalf("set: %+v %v", b, err)
	}
	if _, err = b.Set("10.0.0.5:8402", "admin", 1, 6); err == nil {
		t.Fatal("the same address again moved the revision")
	}
	if _, err = b.Set("10.0.0.6:8402", "admin", 0, 6); err == nil {
		t.Fatal("a stale revision was accepted")
	}
	if _, err = b.Set("web:8402", "admin", 1, 6); err == nil {
		t.Fatal("a host name was accepted")
	}
	b, err = b.Set("", "admin", 1, 7)
	if err != nil || b.Responder != nil || b.Revision != 2 {
		t.Fatalf("clear: %+v %v", b, err)
	}
	if _, err = b.Set("", "admin", 2, 8); err == nil {
		t.Fatal("clearing nothing moved the revision")
	}
}
