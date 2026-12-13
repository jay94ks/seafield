// SPDX-License-Identifier: Apache-2.0

package nodeshell

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/jay94ks/seafield/internal/storage"
)

// Store is the owner node's own session record store: the node shell's
// non-real-time live data (devel: next-version/node-shell-live.md). It is a
// node-local bbolt file, never the cluster state. Records are small and read
// one at a time or a page at a time, never loaded whole.
//
// Retention is bounded from the start: at most MaxRecords records and MaxBytes
// of record data. A Put that would pass either bound removes the oldest closed
// records first; if the open records alone fill the store, Put refuses
// (ErrFull), so the file cannot grow without bound.
type Store struct {
	mu sync.Mutex
	db *storage.DB
}

const (
	// MaxRecords is how many session records the store keeps.
	MaxRecords = 1024
	// MaxBytes is how many bytes of record data the store keeps.
	MaxBytes = 16 << 20
	// MaxRecordBytes bounds one record.
	MaxRecordBytes = 64 << 10
	// MaxPage bounds one page.
	MaxPage = 256
)

// ErrFull: the open sessions alone fill the store.
var ErrFull = errors.New("nodeshell: the session store is full of open sessions")

// Record is one session as the store keeps it. Closed records may be removed
// to make room; Data is the owner's own format.
type Record struct {
	ID      string
	Created int64
	Closed  bool
	Data    json.RawMessage
}

// OpenStore opens the store at path.
func OpenStore(path string) (*Store, error) {
	db, err := storage.Open(path)
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the file.
func (s *Store) Close() error { return s.db.Close() }

func recordKey(id string) string { return "r/" + id }

// orderKey sorts records by creation time, then ID.
func orderKey(created int64, id string) string { return fmt.Sprintf("t/%020d/%s", created, id) }

// Put stores r (a record with the same ID is replaced). It removes the oldest
// closed records first when a bound would be passed.
func (s *Store) Put(r Record) error {
	if r.ID == "" || r.Created < 0 || len(r.ID) > 128 {
		return errors.New("nodeshell: invalid record")
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > MaxRecordBytes {
		return errors.New("nodeshell: record too large")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	writes := map[string][]byte{recordKey(r.ID): raw, orderKey(r.Created, r.ID): []byte(r.ID)}
	if old, err := s.get(r.ID); err == nil && old.Created != r.Created {
		writes[orderKey(old.Created, old.ID)] = nil
	}
	sizes, err := s.db.SizesBounded("r/", MaxRecords+MaxPage, 1<<20)
	if err != nil {
		return err
	}
	total := uint64(len(raw))
	count := 1
	for key, n := range sizes {
		if key != recordKey(r.ID) {
			total += n
			count++
		}
	}
	if count > MaxRecords || total > MaxBytes {
		order, err := s.db.ScanBounded("t/", MaxRecords+MaxPage, 1<<20)
		if err != nil {
			return err
		}
		keys := make([]string, 0, len(order))
		for k := range order {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if count <= MaxRecords && total <= MaxBytes {
				break
			}
			id := string(order[k])
			if id == r.ID {
				continue
			}
			old, err := s.get(id)
			if err != nil || !old.Closed {
				continue
			}
			total -= sizes[recordKey(id)]
			count--
			writes[recordKey(id)], writes[k] = nil, nil
		}
		if count > MaxRecords || total > MaxBytes {
			return ErrFull
		}
	}
	return s.db.Write(writes)
}

func (s *Store) get(id string) (Record, error) {
	raw, err := s.db.GetBounded(recordKey(id), MaxRecordBytes)
	if err != nil {
		return Record{}, err
	}
	var r Record
	return r, json.Unmarshal(raw, &r)
}

// Get returns the record of id.
func (s *Store) Get(id string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.get(id)
	return r, err == nil
}

// Page returns up to limit records after cursor ("" starts at the oldest) in
// creation order, and the cursor of the last one ("" when it was the end).
func (s *Store) Page(cursor string, limit int) ([]Record, string, error) {
	if limit < 1 || limit > MaxPage {
		limit = MaxPage
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	order, err := s.db.ScanBounded("t/", MaxRecords+MaxPage, 1<<20)
	if err != nil {
		return nil, "", err
	}
	keys := make([]string, 0, len(order))
	for k := range order {
		if k > cursor {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var out []Record
	next := ""
	for _, k := range keys {
		if len(out) == limit {
			next = out[len(out)-1].orderKey()
			break
		}
		if r, err := s.get(string(order[k])); err == nil {
			out = append(out, r)
		}
	}
	return out, next, nil
}

func (r Record) orderKey() string { return orderKey(r.Created, r.ID) }
