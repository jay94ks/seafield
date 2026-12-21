// SPDX-License-Identifier: Apache-2.0

package live

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"

	"fmt"
	"github.com/jay94ks/seafield/internal/storage"
	"testing"
)

func put(t *testing.T, r *Receipts, record, id string, revision, expected uint64) {
	t.Helper()
	if err := r.Put(Receipt{Record: record, ID: id, Revision: revision, Expected: expected, At: int64(revision)}); err != nil {
		t.Fatal(err)
	}
}

func TestReceiptExecutedNeedsIDAndRevision(t *testing.T) {
	r := NewReceipts(&MemoryBackend{})
	put(t, r, "vps/a", "op-1", 5, 0)
	if _, e := r.Lookup("vps/a", "op-1", 5); e != Executed {
		t.Fatalf("matching pair: %v", e)
	}
	// The same id with another revision is an older change's receipt.
	if _, e := r.Lookup("vps/a", "op-1", 9); e != OlderReceipt {
		t.Fatalf("revision mismatch: %v", e)
	}
	// No receipt: never evidence, never a re-run.
	if _, e := r.Lookup("vps/a", "op-2", 5); e != NoReceipt {
		t.Fatalf("unknown id: %v", e)
	}
	if _, e := r.Lookup("vps/b", "op-1", 5); e != NoReceipt {
		t.Fatalf("unknown record: %v", e)
	}
}

func TestReceiptChainFormsFromExpected(t *testing.T) {
	r := NewReceipts(&MemoryBackend{})
	put(t, r, "k", "a", 3, 0)
	put(t, r, "k", "b", 7, 3)
	put(t, r, "k", "c", 12, 7)
	if s := r.Verify("k", "c", 12); s != Linked {
		t.Fatalf("whole chain: %v", s)
	}
	if s := r.Verify("k", "b", 12); s != Mismatch {
		t.Fatalf("recorded id is not the receipt's: %v", s)
	}
	if s := r.Verify("k", "unknown", 11); s != Gap {
		t.Fatalf("no receipt at the recorded revision: %v", s)
	}
	if s := r.Verify("k", "c", 11); s != Mismatch {
		t.Fatalf("the id's receipt is at another revision: %v", s)
	}
	if s := r.Verify("k", "b", 9); s != Mismatch {
		t.Fatalf("id known at another revision: %v", s)
	}
}

func TestReceiptChainGapBetweenCurrentAndPrevious(t *testing.T) {
	r := NewReceipts(&MemoryBackend{})
	put(t, r, "k", "a", 3, 0)
	// The change at 12 was made against 9, whose receipt was never kept
	// although older receipts exist: a gap, not truncation.
	put(t, r, "k", "c", 12, 9)
	if s := r.Verify("k", "c", 12); s != Gap {
		t.Fatalf("missing predecessor: %v", s)
	}
}

func TestReceiptHistoryIsBounded(t *testing.T) {
	r := NewReceipts(&MemoryBackend{})
	prev := uint64(0)
	for i := 1; i <= 3*KeepPerRecord; i++ {
		rev := uint64(i * 10)
		put(t, r, "k", fmt.Sprint("op-", i), rev, prev)
		prev = rev
	}
	list, _ := r.rows("k")
	if n := len(list); n != KeepPerRecord {
		t.Fatalf("kept %d, want %d", n, KeepPerRecord)
	}
	last := uint64(3 * KeepPerRecord * 10)
	if s := r.Verify("k", fmt.Sprint("op-", 3*KeepPerRecord), last); s != Truncated {
		t.Fatalf("bounded chain ends truncated: %v", s)
	}
}

func TestReceiptRecordsAreBoundedOnDisk(t *testing.T) {
	old := maxRecords
	maxRecords = 50
	defer func() { maxRecords = old }()
	b := &MemoryBackend{}
	r := NewReceipts(b)
	for i := 0; i < maxRecords+10; i++ {
		put(t, r, fmt.Sprint("rec-", i), "op", 1, 0)
	}
	if r.Records() != maxRecords {
		t.Fatalf("records %d, want %d", r.Records(), maxRecords)
	}
	if _, e := r.Lookup("rec-0", "op", 1); e != NoReceipt {
		t.Fatal("the least recently written record stays")
	}
	if _, e := r.Lookup(fmt.Sprint("rec-", maxRecords+9), "op", 1); e != Executed {
		t.Fatal("the newest record is gone")
	}
	// Per record: one receipt row, one record row, one age row; plus the counters.
	if rows := b.Rows(); rows != 3*maxRecords+1 {
		t.Fatalf("%d rows on disk, want %d", rows, 3*maxRecords+1)
	}
}

func TestReceiptRejectsOldAndInvalid(t *testing.T) {
	r := NewReceipts(&MemoryBackend{})
	put(t, r, "k", "a", 5, 0)
	if r.Put(Receipt{Record: "k", ID: "z", Revision: 4, Expected: 1}) != ErrReceiptOrder {
		t.Fatal("an older receipt was written back")
	}
	if r.Put(Receipt{Record: "k", ID: "z", Revision: 6, Expected: 6}) != ErrReceiptInvalid {
		t.Fatal("Expected must be older than Revision")
	}
	if r.Put(Receipt{Record: "k", ID: "z", Revision: 6, Expected: 5, Result: make([]byte, MaxResultBytes+1)}) != ErrReceiptInvalid {
		t.Fatal("an oversized result was stored")
	}
	if err := r.Put(Receipt{Record: "k", ID: "a", Revision: 5, Expected: 0, At: 5}); err != nil {
		t.Fatalf("the same receipt again must be a no-op: %v", err)
	}
}

// Record names that are prefixes of each other do not share receipts.
func TestReceiptRecordsDoNotCollide(t *testing.T) {
	r := NewReceipts(&MemoryBackend{})
	put(t, r, "a", "x", 1, 0)
	put(t, r, "a/b", "y", 2, 0)
	put(t, r, "ab", "z", 3, 0)
	if _, e := r.Lookup("a", "y", 2); e != NoReceipt {
		t.Fatal("record a read the receipts of a/b")
	}
	if _, e := r.Lookup("a/b", "y", 2); e != Executed {
		t.Fatal("record a/b lost its receipt")
	}
}

// Rows trimmed from a record leave the disk with the Put that trims them, and
// a restart finds the same bounded rows: nothing is pruned later.
func TestReceiptDiskRowsStayWithinTheBoundAcrossRestart(t *testing.T) {
	b := &MemoryBackend{}
	r := NewReceipts(b)
	prev := uint64(0)
	for i := 1; i <= KeepPerRecord+3; i++ {
		put(t, r, "k", fmt.Sprint("op-", i), uint64(i), prev)
		prev = uint64(i)
	}
	// KeepPerRecord receipts + the record row + the age row + the counters.
	if rows := b.Rows(); rows != KeepPerRecord+3 {
		t.Fatalf("%d rows after trimming, want %d", rows, KeepPerRecord+3)
	}
	again := NewReceipts(b) // a restart: nothing to load, nothing to prune
	top := KeepPerRecord + 3
	if _, e := again.Lookup("k", fmt.Sprint("op-", top), uint64(top)); e != Executed {
		t.Fatalf("after restart: %v", e)
	}
	if rows := b.Rows(); rows != KeepPerRecord+3 {
		t.Fatalf("a restart changed the rows: %d", rows)
	}
}

// Receipts are read from the backend on demand: the heap does not grow with
// the number of records (results are not held).
func TestReceiptHeapDoesNotGrowWithRecords(t *testing.T) {
	heap := func(n int) uint64 {
		b := &MemoryBackend{}
		r := NewReceipts(b)
		for i := 0; i < n; i++ {
			if err := r.Put(Receipt{Record: fmt.Sprint("rec-", i), ID: "op", Revision: 1, Result: json.RawMessage(`"` + strings.Repeat("x", 1024) + `"`)}); err != nil {
				t.Fatal(err)
			}
		}
		// The store itself holds no per-record state: its only field is the
		// backend. What the backend holds is the "disk".
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		before := m.HeapAlloc
		// Reading must not retain what it reads.
		for i := 0; i < n; i++ {
			r.Lookup(fmt.Sprint("rec-", i), "op", 1)
			r.Verify(fmt.Sprint("rec-", i), "op", 1)
		}
		runtime.GC()
		runtime.ReadMemStats(&m)
		runtime.KeepAlive(b)
		if m.HeapAlloc > before {
			return m.HeapAlloc - before
		}
		return 0
	}
	small, large := heap(100), heap(1500)
	if large > small+1<<20 {
		t.Fatalf("reads retained %d bytes for 1500 records, %d for 100", large, small)
	}
}

// Verify and Lookup only read: an idle store writes nothing.
func TestReceiptReadsWriteNothing(t *testing.T) {
	b := &MemoryBackend{}
	r := NewReceipts(b)
	put(t, r, "k", "a", 3, 0)
	put(t, r, "k", "b", 7, 3)
	before := b.Writes()
	for i := 0; i < 1000; i++ {
		r.Lookup("k", "b", 7)
		r.Verify("k", "b", 7)
		r.Get("k", 3)
	}
	if b.Writes() != before {
		t.Fatalf("reads wrote %d times", b.Writes()-before)
	}
}

// The node-local bbolt database is a Backend as it is.
var _ Backend = (*storage.DB)(nil)

func TestReceiptsOverBolt(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r := NewReceipts(db)
	put(t, r, "k", "a", 3, 0)
	put(t, r, "k", "b", 7, 3)
	put(t, r, "k/2", "c", 9, 0)
	again := NewReceipts(db)
	if again.Verify("k", "b", 7) != Linked {
		t.Fatal("the chain did not survive a reopen")
	}
	if again.Records() != 2 {
		t.Fatalf("records %d, want 2", again.Records())
	}
}
