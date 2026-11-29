// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"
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

// Ring keeps the newest log lines up to a byte budget. It is memory only:
// nothing is written to disk except the optional last file (WriteLast).
type Ring struct {
	mu      sync.Mutex
	limit   int
	used    int
	entries []Entry // oldest first
	next    uint64
}

// NewRing returns a ring holding up to limit bytes of lines.
func NewRing(limit int) *Ring {
	if limit <= 0 {
		limit = DefaultRingBytes
	}
	return &Ring{limit: limit, next: 1}
}

// Resize changes the budget, dropping the oldest lines when it shrinks.
func (r *Ring) Resize(limit int) {
	if limit <= 0 {
		limit = DefaultRingBytes
	}
	r.mu.Lock()
	r.limit = limit
	r.trim()
	r.mu.Unlock()
}

// Write takes one JSON log line (log/slog's JSON handler writes each
// record with one Write). Lines that are not a JSON object are kept with
// level info and no feature.
func (r *Ring) Write(p []byte) (int, error) {
	line := make([]byte, len(p))
	copy(line, p)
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
	r.add(head.Time, level, Sub(head.Sub), line)
	return len(p), nil
}

func (r *Ring) add(at time.Time, level slog.Level, sub Sub, line []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(line) > r.limit {
		line = line[:r.limit]
	}
	r.entries = append(r.entries, Entry{Seq: r.next, At: at.UTC(), Level: level, Sub: sub, Line: line})
	r.next++
	r.used += len(line)
	r.trim()
}

func (r *Ring) trim() {
	drop := 0
	for r.used > r.limit && drop < len(r.entries) {
		r.used -= len(r.entries[drop].Line)
		drop++
	}
	if drop > 0 {
		clear(r.entries[:drop])
		r.entries = r.entries[drop:]
	}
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
	if len(r.entries) > 0 && q.After > 0 && r.entries[0].Seq > q.After+1 {
		page.Gap = true
	}
	size := 0
	for _, e := range r.entries {
		if e.Seq <= q.After || !q.Since.IsZero() && e.At.Before(q.Since) || e.Level < q.MinLevel || len(q.Subs) > 0 && !containsSub(q.Subs, e.Sub) {
			if e.Seq > page.Next {
				page.Next = e.Seq
			}
			continue
		}
		if size+len(e.Line) > maxBytes && len(page.Entries) > 0 {
			page.More = true
			break
		}
		size += len(e.Line)
		page.Entries = append(page.Entries, e)
		page.Next = e.Seq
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
	for start > 0 && size+len(r.entries[start-1].Line)+1 <= n {
		start--
		size += len(r.entries[start].Line) + 1
	}
	out := make([]byte, 0, size)
	for _, e := range r.entries[start:] {
		out = append(append(out, e.Line...), '\n')
	}
	return out
}
