// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"errors"
	"testing"
)

func recordFor(id CertID, names ...string) CertRecord {
	return CertRecord{ID: id, Names: names, Source: SourceUpload, Creator: "admin", Request: "req"}
}

func TestRecordBookPutDisableDestroy(t *testing.T) {
	b := NewRecordBook([32]byte{1})
	var err error
	if b, err = b.Put(recordFor(9, "a.example")); err != nil {
		t.Fatal(err)
	}
	if b, err = b.Put(recordFor(3, "b.example")); err != nil {
		t.Fatal(err)
	}
	// Records are by id, and CreatedRevision is the order of creation.
	all := b.All()
	if len(all) != 2 || all[0].ID != 3 || all[1].ID != 9 || all[1].CreatedRevision != 1 || all[0].CreatedRevision != 2 {
		t.Fatalf("records %+v", all)
	}
	if _, err = b.Put(recordFor(9, "c.example")); !errors.Is(err, ErrConflict) {
		t.Fatal("a used id was accepted", err)
	}
	pre := recordFor(4, "d.example")
	pre.CreatedRevision = 1
	if _, err = b.Put(pre); err == nil {
		t.Fatal("a caller chose the creation revision")
	}
	if b, err = b.Disable(9, "admin", 5); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Disable(9, "admin", 6); !errors.Is(err, ErrConflict) {
		t.Fatal("disabled twice", err)
	}
	if r, _ := b.Record(9); !r.Disabled() {
		t.Fatal("not disabled")
	}
	if b, err = b.Destroy(9); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Record(9); ok {
		t.Fatal("destroyed record is still there")
	}
	if _, err = b.Destroy(9); !errors.Is(err, ErrConflict) {
		t.Fatal("destroyed twice", err)
	}
	if b.Revision != 4 || b.Validate() != nil {
		t.Fatal("revision", b.Revision, b.Validate())
	}
}

// An adopted record keeps the old cluster's fingerprint resolving to it, and
// one old fingerprint names one record.
func TestRecordBookOldIDResolvesToTheAdoptingRecord(t *testing.T) {
	b := NewRecordBook([32]byte{1})
	old := ID{7}
	r := recordFor(5, "shop.example")
	r.Source, r.Adopted = SourceAdopted, &CertAdopted{OldID: old, OldRevision: 3}
	b, err := b.Put(r)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := b.ByOldID(old)
	if !ok || got.ID != 5 {
		t.Fatal("old id does not resolve", got, ok)
	}
	if _, ok = b.ByOldID(ID{8}); ok {
		t.Fatal("another fingerprint resolved")
	}
	again := recordFor(6, "shop.example")
	again.Source, again.Adopted = SourceAdopted, &CertAdopted{OldID: old}
	if _, err = b.Put(again); !errors.Is(err, ErrConflict) {
		t.Fatal("one old id adopted twice", err)
	}
}

func TestRecordBookValidateAndLimit(t *testing.T) {
	b := NewRecordBook([32]byte{1})
	for i := 1; i <= MaxEntries; i++ {
		var err error
		if b, err = b.Put(recordFor(CertID(i), "a.example")); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := b.Put(recordFor(MaxEntries+1, "a.example")); !errors.Is(err, ErrConflict) {
		t.Fatal("the limit did not hold", err)
	}
	bad := b.Own()
	bad.Records[3].ID = bad.Records[2].ID // out of order and twice
	if bad.Validate() == nil {
		t.Fatal("a book with a repeated id is valid")
	}
	future := b.Own()
	future.Records[0].CreatedRevision = future.Revision + 1
	if future.Validate() == nil {
		t.Fatal("a record created after the book's revision is valid")
	}
	if NewRecordBook([32]byte{}).Validate() == nil {
		t.Fatal("a book without a cluster is valid")
	}
}
