// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"
	"unsafe"
)

// DefaultRingBytes is the ring size without node.yaml diagnostics.size.
const DefaultRingBytes = 8 << 20

// Entry is one ring line: the record as one JSON object, plus the fields
// a read filters on.
type Entry struct {
	Seq   uint64
	At    time.Time
	Level slog.Level
	Sub   Sub
	Line  json.RawMessage
}

// indexCost is what one line's index record counts against the budget, so a
// ring of limit bytes costs limit bytes in all: lines in the buffer and the
// index beside them.
const indexCost = int(unsafe.Sizeof(slot{}))

// maxSubs bounds the feature names the index keeps; a line naming more
// distinct features than that is indexed without one.
const maxSubs = 1024

// slot is the index record of one line in the buffer.
type slot struct {
	seq   uint64
	at    int64 // unix nanoseconds, UTC
	off   int   // where the line starts in the buffer
	n     int
	level int8
	sub   uint16 // index into Ring.subs; 0 = none
}

// Ring keeps the newest log lines up to a byte budget. The lines sit in one
// fixed buffer outside the Go heap (a circular byte area of limit bytes), and
// the compact index beside them counts against the same budget. It is memory
// only: nothing is written to disk except the optional last file (WriteLast).
type Ring struct {
	mu      sync.Mutex
	limit   int
	buf     []byte
	release func()
	head    int    // where the next line is written
	used    int    // line bytes plus indexCost per line
	entries []slot // oldest first
	next    uint64
	subs    []Sub // subs[0] is the empty feature
	subIdx  map[string]uint16
}

// NewRing returns a ring holding up to limit bytes of lines.
func NewRing(limit int) *Ring {
	if limit <= 0 {
		limit = DefaultRingBytes
	}
	r := &Ring{next: 1, subs: []Sub{""}, subIdx: map[string]uint16{}}
	r.setLimit(limit)
	return r
}

func (r *Ring) setLimit(limit int) {
	r.limit = limit
	r.buf, r.release = ringBuffer(limit)
	r.head = 0
}

// Resize changes the budget, dropping the oldest lines when it shrinks.
func (r *Ring) Resize(limit int) {
	if limit <= 0 {
		limit = DefaultRingBytes
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit == r.limit {
		return
	}
	old, oldBuf, release := r.entries, r.buf, r.release
	r.entries, r.used = nil, 0
	r.setLimit(limit)
	// The newest lines that fit, copied in order.
	keep, size := len(old), 0
	for keep > 0 && size+old[keep-1].n+indexCost <= limit {
		keep--
		size += old[keep].n + indexCost
	}
	for _, e := range old[keep:] {
		line := readWrapped(oldBuf, e.off, e.n)
		e.off = r.put(line)
		r.entries = append(r.entries, e)
		r.used += e.n + indexCost
	}
	release()
}

// Write takes one JSON log line (log/slog's JSON handler writes each
// record with one Write). Lines that are not a JSON object are kept with
// level info and no feature.
func (r *Ring) Write(p []byte) (int, error) {
	line := p
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	var head struct {
		Time  time.Time `json:"time"`
		Level string    `json:"level"`
		Sub   string    `json:"sub"`
	}
	_ = json.Unmarshal(line, &head)
	var level slog.Level
	if head.Level == "" || level.UnmarshalText([]byte(head.Level)) != nil {
		level = slog.LevelInfo
	}
	if head.Time.IsZero() {
		head.Time = time.Now()
	}
	r.add(head.Time, level, head.Sub, line)
	return len(p), nil
}

func (r *Ring) add(at time.Time, level slog.Level, sub string, line []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if max := r.limit - indexCost; len(line) > max {
		if max <= 0 {
			return
		}
		line = line[:max]
	}
	r.entries = append(r.entries, slot{
		seq: r.next, at: at.UTC().UnixNano(), off: r.put(line), n: len(line),
		level: int8(level), sub: r.subID(sub),
	})
	r.next++
	r.used += len(line) + indexCost
	r.trim()
}

// subID interns a feature name; the index keeps a number, not a string per line.
func (r *Ring) subID(s string) uint16 {
	if s == "" {
		return 0
	}
	if id, ok := r.subIdx[s]; ok {
		return id
	}
	if len(r.subs) >= maxSubs {
		return 0
	}
	id := uint16(len(r.subs))
	r.subs = append(r.subs, Sub(s))
	r.subIdx[s] = id
	return id
}

// put copies line into the buffer at head, wrapping at the end, and returns
// where it starts. The trim that follows drops every line it overwrote.
func (r *Ring) put(line []byte) int {
	off := r.head
	n := copy(r.buf[off:], line)
	if n < len(line) {
		copy(r.buf, line[n:])
	}
	r.head = (off + len(line)) % len(r.buf)
	return off
}

// readWrapped returns a copy of the n bytes at off in a circular buffer.
func readWrapped(buf []byte, off, n int) []byte {
	out := make([]byte, n)
	k := copy(out, buf[off:])
	if k < n {
		copy(out[k:], buf)
	}
	return out
}

func (r *Ring) trim() {
	drop := 0
	for r.used > r.limit && drop < len(r.entries) {
		r.used -= r.entries[drop].n + indexCost
		drop++
	}
	if drop > 0 {
		// The index slice moves forward; append copies only the live part when
		// it next grows, so the dropped front is not kept.
		r.entries = r.entries[drop:]
	}
}

func (r *Ring) entry(s slot) Entry {
	return Entry{Seq: s.seq, At: time.Unix(0, s.at).UTC(), Level: slog.Level(s.level), Sub: r.subs[s.sub], Line: readWrapped(r.buf, s.off, s.n)}
}

// Query selects ring lines. Zero fields select everything.
type Query struct {
	After    uint64     // only lines with Seq > After (a cursor)
	Since    time.Time  // only lines at or after Since
	Subs     []Sub      // only these features
	MinLevel slog.Level // only this level or higher (zero = info; use LevelDebug for all)
	MaxBytes int        // stop before this many bytes of lines (0 = 1MiB)
}

// Page is a Query result. Next is the cursor for the next read; Gap says
// lines after the cursor were dropped before they could be read.
type Page struct {
	Entries []Entry
	Next    uint64
	Gap     bool
	More    bool
}

// Read returns the lines that match q, oldest first.
func (r *Ring) Read(q Query) Page {
	maxBytes := q.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	page := Page{Next: q.After}
	if len(r.entries) > 0 && q.After > 0 && r.entries[0].seq > q.After+1 {
		page.Gap = true
	}
	size := 0
	for _, s := range r.entries {
		if s.seq <= q.After || !q.Since.IsZero() && time.Unix(0, s.at).Before(q.Since) || slog.Level(s.level) < q.MinLevel || len(q.Subs) > 0 && !containsSub(q.Subs, r.subs[s.sub]) {
			if s.seq > page.Next {
				page.Next = s.seq
			}
			continue
		}
		if size+s.n > maxBytes && len(page.Entries) > 0 {
			page.More = true
			break
		}
		size += s.n
		page.Entries = append(page.Entries, r.entry(s))
		page.Next = s.seq
	}
	return page
}

func containsSub(subs []Sub, s Sub) bool {
	for _, v := range subs {
		if v == s {
			return true
		}
	}
	return false
}

// Tail returns the newest lines that fit in n bytes, oldest first, each
// followed by a newline.
func (r *Ring) Tail(n int) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	start, size := len(r.entries), 0
	for start > 0 && size+r.entries[start-1].n+1 <= n {
		start--
		size += r.entries[start].n + 1
	}
	out := make([]byte, 0, size)
	for _, s := range r.entries[start:] {
		out = append(append(out, readWrapped(r.buf, s.off, s.n)...), '\n')
	}
	return out
}
