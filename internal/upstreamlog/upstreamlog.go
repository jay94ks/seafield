// SPDX-License-Identifier: Apache-2.0

// Package upstreamlog is one node's view of the upstream DNS servers its
// containers' embedded DNS forwards to (devel/design/upstream-dns-levels.md,
// "상태와 실패 기록"). It is node-local and never Raft:
//
//   - Status lives in memory: per (tenant, app, upstream) the last success
//     and failure, the latest answer time and the failures since the last
//     success.
//   - Failures are kept in the node's report database: time, upstream, the
//     asking tenant and app, and the failure kind. Queried names are never
//     known here (the engine does not send them). The one exception is
//     kind EgressCache: sfcd's own lookup of a domain on an app's egress
//     allow list (devel/proposals/app-egress.md), which names that entry.
//
// Records older than the cluster's FailureKeep are removed; a node also
// keeps at most MaxRecords, dropping the oldest first.
package upstreamlog

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/enginedns"
	"github.com/jay94ks/seafield/internal/storage"
	bolt "go.etcd.io/bbolt"
)

const (
	// MaxPage is the largest failure page.
	MaxPage = 100
	// MaxRecords is how many failure records one node keeps.
	MaxRecords = 20000
	// MaxStatus is how many (tenant, app, upstream) rows one node keeps in
	// memory; the least recently seen goes first.
	MaxStatus = 4096
	// Coalesce joins failures of one (tenant, app, upstream, kind) within
	// this window into one record.
	Coalesce = 60 * time.Second
	// flushEvery bounds how often a coalesced record is written again.
	flushEvery = 5 * time.Second

	prefix = "dns-upstream-failures/"
)

// Failure kinds. The engine's "error" (no answer for a reason other than a
// timeout) is network; nxdomain is an answer, not a failure.
const (
	Timeout  = "timeout"
	Refused  = "refused"
	ServFail = "servfail"
	Network  = "network"
	// EgressCache is sfcd failing to resolve a domain of an app's egress
	// allow list: that domain opens nothing until a lookup succeeds.
	EgressCache = "egress-cache"
)

// Kinds lists every failure kind in display order.
var Kinds = []string{Timeout, Refused, ServFail, Network, EgressCache}

var (
	ErrInvalid = errors.New("invalid upstream DNS log query")
	bucket     = []byte("schema-1")
)

// KindOf is the failure kind of an engine result; ok is false for an answer.
func KindOf(result string) (string, bool) {
	switch result {
	case enginedns.Timeout:
		return Timeout, true
	case enginedns.Refused:
		return Refused, true
	case enginedns.ServFail:
		return ServFail, true
	case enginedns.Error:
		return Network, true
	}
	return "", false
}

// Source is who asked: a tenant's app, or (Tenant "") a cluster app.
type Source struct {
	Tenant string `json:",omitempty"`
	App    string `json:",omitempty"`
}

// Status is one upstream as seen by one source's containers on this node.
// Times are Unix ms; 0 means never.
type Status struct {
	Tenant      string `json:",omitempty"`
	App         string `json:",omitempty"`
	Upstream    string
	LastOK      int64  `json:",omitempty"`
	LastFailure int64  `json:",omitempty"`
	LastKind    string `json:",omitempty"`
	// RTTms is the slowest answer of the latest answered fold.
	RTTms int `json:",omitempty"`
	// Failing counts failed queries since the last answer.
	Failing uint64 `json:",omitempty"`
	// Answered and Failed count queries since this sfcd started.
	Answered uint64 `json:",omitempty"`
	Failed   uint64 `json:",omitempty"`
}

// Record is one failure (or, with Count > 1, a run of them).
type Record struct {
	Schema uint8
	ID     string
	Node   string
	// At is the first failure (Unix ms); LastAt the latest one of a run.
	At, LastAt int64
	Count      uint64
	Upstream   string
	Tenant     string `json:",omitempty"`
	App        string `json:",omitempty"`
	Kind       string
	// Name is the egress domain that did not resolve (kind EgressCache
	// only); Reason is the lookup's last error, short.
	Name   string `json:",omitempty"`
	Reason string `json:",omitempty"`
}

// Valid is the shape every stored and relayed record has.
func (r Record) Valid() bool {
	named := r.Kind == EgressCache
	return r.Schema == 1 && r.ID != "" && len(r.ID) <= 32 && r.Node != "" && len(r.Node) <= 128 && r.At > 0 && r.LastAt >= r.At && r.Count >= 1 &&
		r.Upstream != "" && len(r.Upstream) <= 64 && len(r.Tenant) <= 128 && len(r.App) <= 128 && slices.Contains(Kinds, r.Kind) &&
		(r.Name != "") == named && len(r.Name) <= 253 && (r.Reason == "" || named) && len(r.Reason) <= 128
}

// Cursor orders records newest first: by At, then Node, then ID, all
// descending. A page holds the records strictly after its cursor.
type Cursor struct {
	At   int64
	Node string
	ID   string
}

func (c Cursor) String() string {
	return strconv.FormatInt(c.At, 10) + "/" + c.Node + "/" + c.ID
}

// ParseCursor reads Cursor.String; "" is the start.
func ParseCursor(s string) (Cursor, bool, error) {
	if s == "" {
		return Cursor{}, false, nil
	}
	parts := strings.Split(s, "/")
	if len(s) > 512 || len(parts) != 3 || parts[1] == "" || parts[2] == "" {
		return Cursor{}, false, ErrInvalid
	}
	at, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || at <= 0 {
		return Cursor{}, false, ErrInvalid
	}
	return Cursor{At: at, Node: parts[1], ID: parts[2]}, true, nil
}

// Of is the cursor of r.
func Of(r Record) Cursor { return Cursor{At: r.At, Node: r.Node, ID: r.ID} }

// Before reports whether a comes after b in newest-first order.
func Before(a, b Cursor) bool {
	if a.At != b.At {
		return a.At < b.At
	}
	if a.Node != b.Node {
		return a.Node < b.Node
	}
	return a.ID < b.ID
}

// Sort puts records newest first.
func Sort(records []Record) {
	slices.SortFunc(records, func(a, b Record) int {
		switch {
		case Before(Of(b), Of(a)):
			return -1
		case Before(Of(a), Of(b)):
			return 1
		}
		return 0
	})
}

// Query selects failure records. AllTenants (a cluster reader) sees every
// source, cluster apps included; otherwise Tenant is required and only its
// records match. App, Upstream and Kind narrow further; Since and Until
// (Unix ms, 0 = open) bound the run's time.
type Query struct {
	Node       string `json:",omitempty"`
	AllTenants bool   `json:",omitempty"`
	Tenant     string `json:",omitempty"`
	App        string `json:",omitempty"`
	Upstream   string `json:",omitempty"`
	Kind       string `json:",omitempty"`
	Since      int64  `json:",omitempty"`
	Until      int64  `json:",omitempty"`
	After      string `json:",omitempty"`
	Limit      int
}

func (q Query) Valid() bool {
	_, _, err := ParseCursor(q.After)
	return err == nil && q.Limit >= 1 && q.Limit <= MaxPage && len(q.Node) <= 128 &&
		(q.AllTenants || q.Tenant != "") && len(q.Tenant) <= 128 && len(q.App) <= 128 && (q.App == "" || q.Tenant != "") &&
		len(q.Upstream) <= 64 && (q.Kind == "" || slices.Contains(Kinds, q.Kind)) && q.Since >= 0 && q.Until >= 0 && (q.Until == 0 || q.Since <= q.Until)
}

func (q Query) match(r Record) bool {
	return (q.AllTenants && q.Tenant == "" || r.Tenant == q.Tenant) && (q.App == "" || r.App == q.App) && (q.Upstream == "" || r.Upstream == q.Upstream) &&
		(q.Kind == "" || r.Kind == q.Kind) && (q.Since == 0 || r.LastAt >= q.Since) && (q.Until == 0 || r.At <= q.Until)
}

// Page is a newest-first page. Next is empty at the end. Counts are the
// failed queries per kind over every matching record, not only this page.
// Missing names the nodes whose records could not be read.
type Page struct {
	Items   []Record
	Next    string            `json:",omitempty"`
	Counts  map[string]uint64 `json:",omitempty"`
	Missing []string          `json:",omitempty"`
}

// Merge joins node pages for one query into one newest-first page of at
// most limit records.
func Merge(pages []Page, limit int) Page {
	out := Page{Items: []Record{}, Counts: map[string]uint64{}}
	more := false
	for _, p := range pages {
		out.Items = append(out.Items, p.Items...)
		out.Missing = append(out.Missing, p.Missing...)
		for k, n := range p.Counts {
			out.Counts[k] += n
		}
		more = more || p.Next != ""
	}
	Sort(out.Items)
	if len(out.Items) > limit {
		out.Items, more = out.Items[:limit], true
	}
	if more && len(out.Items) > 0 {
		out.Next = Of(out.Items[len(out.Items)-1]).String()
	}
	slices.Sort(out.Missing)
	out.Missing = slices.Compact(out.Missing)
	return out
}

type statusKey struct{ tenant, app, upstream string }

type runKey struct{ tenant, app, upstream, kind, name string }

type run struct {
	key   string
	rec   Record
	dirty bool
}

// Store is one node's log.
type Store struct {
	db   *storage.DB
	node string

	mu        sync.Mutex
	keep      time.Duration
	status    map[statusKey]*Status
	seen      map[statusKey]int64
	runs      map[runKey]*run
	count     int
	lastFlush time.Time
	lastPrune time.Time
}

// Open uses db (the node's own report database) for node.
func Open(db *storage.DB, node string, keep time.Duration) (*Store, error) {
	if db == nil || node == "" || strings.Contains(node, "/") || keep <= 0 {
		return nil, ErrInvalid
	}
	s := &Store{db: db, node: node, keep: keep, status: map[statusKey]*Status{}, seen: map[statusKey]int64{}, runs: map[runKey]*run{}}
	err := db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(bucket).Cursor()
		p := []byte(prefix)
		for k, _ := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, _ = c.Next() {
			s.count++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Node is the node this log belongs to.
func (s *Store) Node() string { return s.node }

// SetKeep changes how long records are kept; a shorter keep removes the
// older records at once.
func (s *Store) SetKeep(keep time.Duration, now time.Time) error {
	if keep <= 0 {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	shorter := keep < s.keep
	s.keep = keep
	if !shorter {
		return nil
	}
	return s.pruneLocked(now)
}

// Observe takes one engine result from src's container. changed is true
// when what a reader would show moved: a new row, an upstream starting or
// stopping to fail, another failure kind, or a new failure record. Repeats
// of the same state only count up.
func (s *Store) Observe(src Source, r enginedns.Result, now time.Time) (changed bool, err error) {
	if r.Upstream == "" || len(r.Upstream) > 64 || r.Count < 1 {
		return false, ErrInvalid
	}
	at := now.UnixMilli()
	count := uint64(r.Count)
	kind, failed := KindOf(r.Result)
	s.mu.Lock()
	defer s.mu.Unlock()
	sk := statusKey{src.Tenant, src.App, r.Upstream}
	st := s.status[sk]
	if st == nil {
		if len(s.status) >= MaxStatus {
			s.evictStatusLocked()
		}
		st = &Status{Tenant: src.Tenant, App: src.App, Upstream: r.Upstream}
		s.status[sk] = st
		changed = true
	}
	s.seen[sk] = at
	if !failed {
		changed = changed || st.Failing > 0
		st.LastOK, st.RTTms, st.Failing = at, r.RTTms, 0
		st.Answered += count
		return changed, s.maybeFlushLocked(now)
	}
	changed = changed || st.Failing == 0 || st.LastKind != kind
	st.LastFailure, st.LastKind = at, kind
	st.Failing += count
	st.Failed += count
	rk := runKey{src.Tenant, src.App, r.Upstream, kind, ""}
	if cur := s.runs[rk]; cur != nil && at-cur.rec.LastAt <= Coalesce.Milliseconds() {
		cur.rec.LastAt, cur.rec.Count, cur.dirty = at, cur.rec.Count+count, true
		return changed, s.maybeFlushLocked(now)
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return changed, err
	}
	rec := Record{Schema: 1, ID: hex.EncodeToString(id[:]), Node: s.node, At: at, LastAt: at, Count: count, Upstream: r.Upstream, Tenant: src.Tenant, App: src.App, Kind: kind}
	if !rec.Valid() {
		return changed, ErrInvalid
	}
	s.runs[rk] = &run{key: recordKey(rec), rec: rec, dirty: true}
	s.count++
	// A new run is written at once so the first failure is never lost to
	// a crash; repeats wait for the next flush.
	return true, s.flushLocked(now)
}

// ObserveEgress records that sfcd could not resolve name, a domain of
// src's egress allow list, last asking upstream ("none" when the app has
// no upstream to ask). It leaves the upstream status rows alone: those
// are the engine's view of its queries. Failures of one name within
// Coalesce join one record; changed is true for a new record.
func (s *Store) ObserveEgress(src Source, upstream, name, reason string, now time.Time) (changed bool, err error) {
	if upstream == "" || len(upstream) > 64 || name == "" || len(name) > 253 {
		return false, ErrInvalid
	}
	if len(reason) > 128 {
		reason = reason[:128]
	}
	at := now.UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	rk := runKey{src.Tenant, src.App, upstream, EgressCache, name}
	if cur := s.runs[rk]; cur != nil && at-cur.rec.LastAt <= Coalesce.Milliseconds() {
		cur.rec.LastAt, cur.rec.Count, cur.rec.Reason, cur.dirty = at, cur.rec.Count+1, reason, true
		return false, s.maybeFlushLocked(now)
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return false, err
	}
	rec := Record{Schema: 1, ID: hex.EncodeToString(id[:]), Node: s.node, At: at, LastAt: at, Count: 1, Upstream: upstream, Tenant: src.Tenant, App: src.App, Kind: EgressCache, Name: name, Reason: reason}
	if !rec.Valid() {
		return false, ErrInvalid
	}
	s.runs[rk] = &run{key: recordKey(rec), rec: rec, dirty: true}
	s.count++
	return true, s.flushLocked(now)
}

func recordKey(r Record) string {
	return fmt.Sprintf("%s%016x/%s", prefix, r.At, r.ID)
}

func (s *Store) evictStatusLocked() {
	var oldest statusKey
	first := true
	for k, at := range s.seen {
		if first || at < s.seen[oldest] {
			oldest, first = k, false
		}
	}
	delete(s.status, oldest)
	delete(s.seen, oldest)
}

func (s *Store) maybeFlushLocked(now time.Time) error {
	if now.Sub(s.lastFlush) < flushEvery {
		return nil
	}
	return s.flushLocked(now)
}

// Flush writes coalesced runs now (before a read, and on shutdown).
func (s *Store) Flush(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushLocked(now)
}

func (s *Store) flushLocked(now time.Time) error {
	s.lastFlush = now
	writes := map[string][]byte{}
	cut := now.Add(-Coalesce).UnixMilli()
	for k, r := range s.runs {
		if r.dirty {
			raw, err := json.Marshal(r.rec)
			if err != nil {
				return err
			}
			writes[r.key] = raw
			r.dirty = false
		}
		if r.rec.LastAt < cut {
			delete(s.runs, k)
		}
	}
	if len(writes) > 0 {
		if err := s.db.Write(writes); err != nil {
			return err
		}
	}
	if s.count > MaxRecords || now.Sub(s.lastPrune) >= time.Minute {
		return s.pruneLocked(now)
	}
	return nil
}

// pruneLocked removes records whose run ended before keep, and the oldest
// ones past MaxRecords. Keys sort by start time, so it walks from the
// oldest and stops at the first record it keeps by both rules.
func (s *Store) pruneLocked(now time.Time) error {
	s.lastPrune = now
	cut := now.Add(-s.keep).UnixMilli()
	removed := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		c := tx.Bucket(bucket).Cursor()
		p := []byte(prefix)
		for k, v := c.Seek(p); k != nil && bytes.HasPrefix(k, p); k, v = c.Next() {
			var r Record
			bad := json.Unmarshal(v, &r) != nil || !r.Valid()
			over := s.count-removed > MaxRecords
			if !bad && !over && r.LastAt >= cut {
				if r.At >= cut {
					break
				}
				// A run that started before the cut but is still going
				// stays; later keys may still be old runs.
				continue
			}
			if err := c.Delete(); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.count -= removed
	return nil
}

// Status lists the rows src can see, by upstream: every row for a cluster
// reader (all true), else only tenant's.
func (s *Store) Status(all bool, tenant string) []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Status{}
	for _, st := range s.status {
		if all && tenant == "" || st.Tenant == tenant && tenant != "" {
			out = append(out, *st)
		}
	}
	slices.SortFunc(out, func(a, b Status) int {
		return strings.Compare(a.Tenant+"\x00"+a.App+"\x00"+a.Upstream, b.Tenant+"\x00"+b.App+"\x00"+b.Upstream)
	})
	return out
}

// Page reads this node's records matching q, newest first, after q.After.
func (s *Store) Page(q Query, now time.Time) (Page, error) {
	if !q.Valid() {
		return Page{}, ErrInvalid
	}
	after, has, _ := ParseCursor(q.After)
	s.mu.Lock()
	if err := s.flushLocked(now); err != nil {
		s.mu.Unlock()
		return Page{}, err
	}
	cut := now.Add(-s.keep).UnixMilli()
	s.mu.Unlock()
	out := Page{Items: []Record{}, Counts: map[string]uint64{}}
	err := s.db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(bucket).Cursor()
		p := []byte(prefix)
		k, v := c.Seek([]byte(prefix + "g"))
		if k == nil {
			k, v = c.Last()
		} else {
			k, v = c.Prev()
		}
		for ; k != nil && bytes.HasPrefix(k, p); k, v = c.Prev() {
			var r Record
			if json.Unmarshal(v, &r) != nil || !r.Valid() || r.LastAt < cut || !q.match(r) {
				continue
			}
			out.Counts[r.Kind] += r.Count
			if has && !Before(Of(r), after) {
				continue
			}
			if len(out.Items) == q.Limit {
				out.Next = Of(out.Items[len(out.Items)-1]).String()
				continue
			}
			out.Items = append(out.Items, r)
		}
		return nil
	})
	if err != nil {
		return Page{}, err
	}
	return out, nil
}
