// SPDX-License-Identifier: Apache-2.0

package nodeshell

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func rec(i int, closed bool) Record {
	return Record{ID: fmt.Sprintf("s%05d", i), Created: int64(1000 + i), Closed: closed, Data: json.RawMessage(`{"user":"u"}`)}
}

func TestStorePersistsAndPages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if err := s.Put(rec(i, i < 8)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if r, ok := s.Get("s00003"); !ok || !r.Closed {
		t.Fatalf("record lost over a restart: %+v", r)
	}
	var seen []string
	cursor := ""
	for {
		page, next, err := s.Page(cursor, 4)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page {
			seen = append(seen, r.ID)
		}
		if next == "" {
			break
		}
		cursor = next
	}
	if len(seen) != 10 || seen[0] != "s00000" || seen[9] != "s00009" {
		t.Fatalf("paging: %v", seen)
	}
	// an update keeps one record and moves nothing
	r := rec(2, true)
	r.Data = json.RawMessage(`{"user":"v"}`)
	if err := s.Put(r); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Page("", MaxPage); len(got) != 10 {
		t.Fatalf("update duplicated: %d", len(got))
	}
}

func TestStoreRetentionIsBounded(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < MaxRecords+300; i++ {
		if err := s.Put(rec(i, true)); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := s.Page("", MaxPage)
	if err != nil || len(got) != MaxPage {
		t.Fatalf("page: %d %v", len(got), err)
	}
	if _, ok := s.Get(rec(0, true).ID); ok {
		t.Fatal("the oldest closed record was kept")
	}
	if _, ok := s.Get(rec(MaxRecords+299, true).ID); !ok {
		t.Fatal("the newest record was dropped")
	}
	sizes, _ := s.db.SizesBounded("r/", MaxRecords+MaxPage, 1<<20)
	if len(sizes) > MaxRecords {
		t.Fatalf("%d records kept", len(sizes))
	}
	// open sessions are never evicted: a store full of them refuses
	o, err := OpenStore(filepath.Join(t.TempDir(), "open.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	var refused error
	for i := 0; i < MaxRecords+1 && refused == nil; i++ {
		refused = o.Put(rec(i, false))
	}
	if !errors.Is(refused, ErrFull) {
		t.Fatalf("a store of open sessions took one more: %v", refused)
	}
}
