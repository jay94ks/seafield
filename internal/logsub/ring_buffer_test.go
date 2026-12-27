// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"fmt"
	"math/rand"
	"runtime"
	"strings"
	"testing"
)

func ringLine(i, size int) []byte {
	pad := ""
	if size > 60 {
		pad = strings.Repeat("x", size-60)
	}
	return []byte(fmt.Sprintf(`{"time":"2026-01-01T00:00:00Z","level":"INFO","sub":"s%d","msg":"%d%s"}`, i%3, i, pad))
}

// Lines of mixed sizes wrap around the end of the buffer many times; what is
// read back is exactly the newest lines, whole, in order, within the budget.
func TestRingBufferWrapKeepsNewestLinesWhole(t *testing.T) {
	const limit = 4096
	r := NewRing(limit)
	rnd := rand.New(rand.NewSource(7))
	var all [][]byte
	for i := 0; i < 5000; i++ {
		l := ringLine(i, 60+rnd.Intn(300))
		all = append(all, l)
		_, _ = r.Write(append(append([]byte{}, l...), '\n'))
		if r.used > limit {
			t.Fatalf("budget exceeded after %d lines: %d > %d", i, r.used, limit)
		}
	}
	page := r.Read(Query{MaxBytes: 1 << 30})
	if len(page.Entries) == 0 {
		t.Fatal("nothing kept")
	}
	first := int(page.Entries[0].Seq) - 1
	for k, e := range page.Entries {
		if string(e.Line) != string(all[first+k]) {
			t.Fatalf("line %d differs:\n got %s\nwant %s", first+k, e.Line, all[first+k])
		}
	}
	if last := page.Entries[len(page.Entries)-1]; int(last.Seq) != len(all) {
		t.Fatalf("newest line missing: seq %d of %d", last.Seq, len(all))
	}
	// Sizes: kept lines plus their index never pass the limit, and a line
	// older than the kept ones really was dropped, not overwritten in place.
	sum := 0
	for _, e := range page.Entries {
		sum += len(e.Line) + indexCost
	}
	if sum > limit {
		t.Fatalf("kept %d bytes in a ring of %d", sum, limit)
	}
	if first == 0 {
		t.Fatal("expected older lines to be dropped")
	}
}

// A line read out is a copy: changing it, or writing more lines over its
// place, never changes what an earlier read returned.
func TestRingBufferReadsAreCopies(t *testing.T) {
	r := NewRing(1024)
	_, _ = r.Write(ringLine(1, 100))
	got := r.Read(Query{}).Entries[0].Line
	want := string(got)
	for i := 2; i < 100; i++ {
		_, _ = r.Write(ringLine(i, 100))
	}
	if string(got) != want {
		t.Fatalf("an earlier read changed: %s", got)
	}
	got[0] = 'X'
	for _, e := range r.Read(Query{}).Entries {
		if e.Line[0] == 'X' {
			t.Fatal("writing to a read line reached the ring")
		}
	}
	if tail := r.Tail(1 << 20); len(tail) == 0 || tail[0] == 'X' {
		t.Fatalf("tail %q", tail)
	}
}

// Resize keeps the newest lines that fit the new budget, in order, and
// the ring keeps working across the wrap afterwards.
func TestRingBufferResizeKeepsNewest(t *testing.T) {
	r := NewRing(8192)
	for i := 0; i < 300; i++ {
		_, _ = r.Write(ringLine(i, 120))
	}
	r.Resize(2048)
	if r.used > 2048 {
		t.Fatalf("used %d after shrink", r.used)
	}
	page := r.Read(Query{MaxBytes: 1 << 30})
	if len(page.Entries) == 0 || int(page.Entries[len(page.Entries)-1].Seq) != 300 {
		t.Fatalf("newest line lost: %d entries", len(page.Entries))
	}
	for k, e := range page.Entries {
		want := ringLine(int(e.Seq)-1, 120)
		if string(e.Line) != string(want) {
			t.Fatalf("entry %d (seq %d) differs", k, e.Seq)
		}
	}
	r.Resize(16384)
	for i := 300; i < 600; i++ {
		_, _ = r.Write(ringLine(i, 120))
	}
	page = r.Read(Query{MaxBytes: 1 << 30})
	for _, e := range page.Entries {
		if string(e.Line) != string(ringLine(int(e.Seq)-1, 120)) {
			t.Fatalf("seq %d differs after grow", e.Seq)
		}
	}
}

// A line longer than the whole budget is cut to what fits, not dropped
// and not written over other lines.
func TestRingBufferOversizeLine(t *testing.T) {
	r := NewRing(512)
	_, _ = r.Write(ringLine(1, 100))
	_, _ = r.Write(ringLine(2, 5000))
	page := r.Read(Query{MaxBytes: 1 << 30})
	if len(page.Entries) != 1 || len(page.Entries[0].Line) != 512-indexCost {
		t.Fatalf("entries %d", len(page.Entries))
	}
	if r.used > 512 {
		t.Fatalf("used %d", r.used)
	}
}

// Feature names are numbers in the index; the same name is one string and
// a flood of distinct names stops at the bound without breaking reads.
func TestRingBufferInternsFeatureNames(t *testing.T) {
	r := NewRing(1 << 20)
	for i := 0; i < maxSubs+50; i++ {
		_, _ = r.Write([]byte(fmt.Sprintf(`{"level":"INFO","sub":"f%d","msg":"m"}`, i)))
	}
	if len(r.subs) != maxSubs {
		t.Fatalf("subs %d", len(r.subs))
	}
	page := r.Read(Query{Subs: []Sub{"f3"}, MaxBytes: 1 << 30})
	if len(page.Entries) != 1 || page.Entries[0].Sub != "f3" {
		t.Fatalf("filter by feature: %d entries", len(page.Entries))
	}
}

// The point of the buffer: a full 32 MiB ring is not on the Go heap, so the
// collector neither counts it nor lets it double.
func TestRingBufferStaysOffTheHeap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("anonymous mapping is used on linux only")
	}
	const limit = 32 << 20
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	r := NewRing(limit)
	line := ringLine(1, 400)
	for r.used < limit-1024 {
		_, _ = r.Write(line)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	// The index (about 80k slots) is the only heap part: well under 8 MiB.
	if grew := int64(after.HeapAlloc) - int64(before.HeapAlloc); grew > 8<<20 {
		t.Fatalf("heap grew by %d bytes for a %d byte ring", grew, limit)
	}
	if len(r.entries) < 50000 {
		t.Fatalf("only %d lines held", len(r.entries))
	}
}
