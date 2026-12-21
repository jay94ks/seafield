// SPDX-License-Identifier: Apache-2.0

package live

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Receipts: the live side of "executed" (devel: next-version/receipt-ledger.md).
//
// A Raft record keeps one current pair (action id, revision it produced). The
// receipt of that action is live: it carries the same id and revision, the
// Expected revision the change was made against (every change is a CAS, so the
// receipts of one record chain by themselves), and the result report. A
// receipt found for the record's id whose revision equals the recorded one
// means the action executed. A missing receipt never means "run it again": the
// caller decides from the record's current state. A receipt of the same id
// with another revision belongs to an older change and is no evidence.
//
// Nothing is held in memory. Receipts live in the node-local database and are
// read by key on demand: one record's receipts are a short key range. The
// store keeps at least the current and the previous receipt of each record and
// at most KeepPerRecord; it holds at most MaxRecords records (the least
// recently written is dropped whole) and MaxResultBytes per result. Every
// Put is one atomic write that adds the receipt, trims the record and, when
// the store is full, drops the oldest record, so there is no prune to retry
// and the rows on disk stay within the bounds across restarts.

const (
	// KeepPerRecord is how many receipts of one record are kept (the newest).
	KeepPerRecord = 4
	// MaxRecords bounds the records one store holds.
	MaxRecords = 65536
	// MaxResultBytes bounds one result report.
	MaxResultBytes = 8 << 10
)

var (
	// ErrReceiptInvalid: the receipt is empty or too large.
	ErrReceiptInvalid = errors.New("live: invalid receipt")
	// ErrReceiptOrder: a receipt must be newer than the newest one kept.
	ErrReceiptOrder = errors.New("live: receipt is not newer than the newest one")
)

// Receipt is one executed action of one record.
type Receipt struct {
	Record   string // the guarded record (a Raft key)
	ID       string // the action id the record named
	Revision uint64 // the revision this action produced
	Expected uint64 // the revision it was made against (0: created)
	At       int64
	Result   json.RawMessage `json:",omitempty"` // the result report; bounded
}

// Evidence is what Lookup concludes about a record's recorded pair.
type Evidence int

const (
	// NoReceipt: no receipt for the id. Never re-run: read the record.
	NoReceipt Evidence = iota
	// Executed: a receipt for the id with the recorded revision exists.
	Executed
	// OlderReceipt: a receipt of the same id has another revision. It is an
	// older change's receipt, no evidence.
	OlderReceipt
)

func (e Evidence) String() string {
	switch e {
	case Executed:
		return "executed"
	case OlderReceipt:
		return "older-receipt"
	}
	return "no-receipt"
}

// Backend is the node-local key-value store (storage.DB in the daemon). A nil
// value in Write deletes; the keys of one Write change together.
type Backend interface {
	Write(values map[string][]byte) error
	// ScanFirst returns the first n rows under prefix, keys in order.
	ScanFirst(prefix string, n int) ([]string, map[string][]byte, error)
}

// Receipts is the receipt store of one node.
type Receipts struct {
	mu      sync.Mutex // serialises writers; readers use the backend directly
	backend Backend
}

const (
	receiptRows = "live-receipt/"   // <len>:<record>/<revision> -> Receipt
	receiptMeta = "live-receipt-m"  // store counters
	receiptRec  = "live-receipt-r/" // <len>:<record> -> age key
	receiptAge  = "live-receipt-a/" // <seq> -> record
)

func recordPrefix(record string) string {
	return fmt.Sprintf("%s%d:%s/", receiptRows, len(record), record)
}
func receiptKey(record string, revision uint64) string {
	return fmt.Sprintf("%s%020d", recordPrefix(record), revision)
}
func recordRow(record string) string { return fmt.Sprintf("%s%d:%s", receiptRec, len(record), record) }
func ageKey(seq uint64) string       { return fmt.Sprintf("%s%020d", receiptAge, seq) }

type meta struct {
	Seq     uint64 // the last age sequence handed out
	Records int
}

// maxRecords is MaxRecords; tests lower it.
var maxRecords = MaxRecords

// NewReceipts opens the store over backend.
func NewReceipts(backend Backend) *Receipts { return &Receipts{backend: backend} }

func (r *Receipts) rows(record string) ([]Receipt, error) {
	keys, rows, err := r.backend.ScanFirst(recordPrefix(record), KeepPerRecord*4)
	if err != nil {
		return nil, err
	}
	out := make([]Receipt, 0, len(keys))
	for _, k := range keys {
		var c Receipt
		if json.Unmarshal(rows[k], &c) != nil || c.Record != record || c.ID == "" || c.Revision == 0 {
			continue // an unreadable row is never trusted
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Revision < out[j].Revision })
	return out, nil
}

func (r *Receipts) readMeta() (meta, error) {
	_, rows, err := r.backend.ScanFirst(receiptMeta, 1)
	if err != nil {
		return meta{}, err
	}
	var m meta
	if raw, ok := rows[receiptMeta]; ok {
		_ = json.Unmarshal(raw, &m)
	}
	return m, nil
}

// Put stores the receipt of an executed action. It must be newer than the
// newest receipt kept for its record (an old receipt cannot be written back);
// the same receipt again is a no-op. One atomic write does everything.
func (r *Receipts) Put(c Receipt) error {
	if c.Record == "" || c.ID == "" || c.Revision == 0 || c.Expected >= c.Revision || len(c.Result) > MaxResultBytes {
		return ErrReceiptInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	list, err := r.rows(c.Record)
	if err != nil {
		return err
	}
	if len(list) != 0 {
		last := list[len(list)-1]
		if last.ID == c.ID && last.Revision == c.Revision {
			return nil
		}
		if c.Revision <= last.Revision {
			return ErrReceiptOrder
		}
	}
	m, err := r.readMeta()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	batch := map[string][]byte{receiptKey(c.Record, c.Revision): raw}
	list = append(list, c)
	for len(list) > KeepPerRecord {
		batch[receiptKey(c.Record, list[0].Revision)] = nil
		list = list[1:]
	}
	// The record's place in the age order moves to the newest.
	_, recs, err := r.backend.ScanFirst(recordRow(c.Record), 1)
	if err != nil {
		return err
	}
	if old, known := recs[recordRow(c.Record)]; known {
		batch[string(old)] = nil
	} else {
		m.Records++
	}
	m.Seq++
	batch[ageKey(m.Seq)] = []byte(c.Record)
	batch[recordRow(c.Record)] = []byte(ageKey(m.Seq))
	if m.Records > maxRecords {
		keys, ages, err := r.backend.ScanFirst(receiptAge, 1)
		if err != nil {
			return err
		}
		if len(keys) != 0 {
			// Each Put adds at most one record, so one drop keeps the bound.
			if oldest := string(ages[keys[0]]); oldest != c.Record {
				dropped, err := r.rows(oldest)
				if err != nil {
					return err
				}
				for _, d := range dropped {
					batch[receiptKey(oldest, d.Revision)] = nil
				}
				batch[keys[0]] = nil
				batch[recordRow(oldest)] = nil
				m.Records--
			}
		}
	}
	rawMeta, _ := json.Marshal(m)
	batch[receiptMeta] = rawMeta
	return r.backend.Write(batch)
}

// Get returns the receipt of record at revision.
func (r *Receipts) Get(record string, revision uint64) (Receipt, bool) {
	list, err := r.rows(record)
	if err != nil {
		return Receipt{}, false
	}
	for _, c := range list {
		if c.Revision == revision {
			return c, true
		}
	}
	return Receipt{}, false
}

// Lookup judges the record's recorded pair (id, revision). It never writes.
func (r *Receipts) Lookup(record, id string, revision uint64) (Receipt, Evidence) {
	list, err := r.rows(record)
	if err != nil {
		return Receipt{}, NoReceipt
	}
	older := false
	for _, c := range list {
		if c.ID != id {
			continue
		}
		if c.Revision == revision {
			return c, Executed
		}
		older = true
	}
	if older {
		return Receipt{}, OlderReceipt
	}
	return Receipt{}, NoReceipt
}

// ChainState is the verdict of Verify.
type ChainState int

const (
	// Linked: every receipt from the current one back leads to the previous
	// one by its Expected revision, as far as receipts are kept.
	Linked ChainState = iota
	// Truncated: the chain ends at the oldest receipt kept, whose Expected
	// revision is older than anything kept. Normal once history is bounded.
	Truncated
	// Gap: a receipt that must exist is missing (between the current one and
	// the previous one, or the current one itself): abnormal.
	Gap
	// Mismatch: the current receipt's id or revision is not the recorded one.
	Mismatch
)

func (s ChainState) String() string {
	return [...]string{"linked", "truncated", "gap", "mismatch"}[s]
}

// Verify walks the chain of record's receipts from the recorded pair
// (id, revision) back through the Expected revisions. It reads only.
func (r *Receipts) Verify(record, id string, revision uint64) ChainState {
	list, err := r.rows(record)
	if err != nil {
		return Gap
	}
	at := func(rev uint64) (Receipt, bool) {
		for _, c := range list {
			if c.Revision == rev {
				return c, true
			}
		}
		return Receipt{}, false
	}
	cur, ok := at(revision)
	if !ok {
		if slices.ContainsFunc(list, func(c Receipt) bool { return c.ID == id }) {
			return Mismatch
		}
		return Gap
	}
	if cur.ID != id {
		return Mismatch
	}
	oldest := list[0].Revision
	for steps := 0; steps < KeepPerRecord+1; steps++ {
		if cur.Expected == 0 {
			return Linked // the record was created by this receipt
		}
		prev, ok := at(cur.Expected)
		if !ok {
			if cur.Expected < oldest {
				return Truncated
			}
			return Gap
		}
		cur = prev
	}
	return Linked
}

// Records is the number of records held (tests, diagnostics).
func (r *Receipts) Records() int {
	m, err := r.readMeta()
	if err != nil {
		return 0
	}
	return m.Records
}

// MemoryBackend is an in-memory Backend (tests and fakes).
type MemoryBackend struct {
	mu     sync.Mutex
	rows   map[string][]byte
	writes int
}

func (m *MemoryBackend) Write(values map[string][]byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string][]byte{}
	}
	m.writes++
	for k, v := range values {
		if v == nil {
			delete(m.rows, k)
		} else {
			m.rows[k] = v
		}
	}
	return nil
}

func (m *MemoryBackend) ScanFirst(prefix string, n int) ([]string, map[string][]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keys []string
	for k := range m.rows {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > n {
		keys = keys[:n]
	}
	out := map[string][]byte{}
	for _, k := range keys {
		out[k] = m.rows[k]
	}
	return keys, out, nil
}

// Rows counts the rows held (tests).
func (m *MemoryBackend) Rows() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

// Writes counts the Write calls (tests).
func (m *MemoryBackend) Writes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.writes
}
