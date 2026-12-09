// SPDX-License-Identifier: Apache-2.0

package state

import (
	"maps"
	"slices"
	"sync"
)

// ReadLog records what a reader of one State looked at: object keys, object
// prefixes, and the parts of the State that are not objects. Incremental
// validation checks a check's declared inputs against it
// (devel/design/incremental-validation.md 4). Only tests and the shadow
// validation mode use it; production States carry none.
type ReadLog struct {
	mu       sync.Mutex
	keys     map[string]bool
	prefixes map[string]bool
	other    map[string]bool
}

// ReadLog parts that are not objects.
const (
	ReadIndex      = "index"
	ReadEpoch      = "module-epoch"
	ReadResults    = "results"
	ReadPrincipals = "principals"
	ReadReports    = "reports"
	ReadReceipts   = "receipts"
)

// Recording returns s that also writes every read to log. Its ObjectsID is
// new on every call, like under the test tracer, so a memo keyed by it never
// hits and every reader really reads what it depends on.
func (s State) Recording(log *ReadLog) State {
	s.reads = log
	return s
}

func (s State) readKey(key string, prefix bool) {
	traceObjectRead(key, prefix)
	if s.reads == nil {
		return
	}
	s.reads.mu.Lock()
	defer s.reads.mu.Unlock()
	m := &s.reads.keys
	if prefix {
		m = &s.reads.prefixes
	}
	if *m == nil {
		*m = map[string]bool{}
	}
	(*m)[key] = true
}

func (s State) readOther(part string) {
	if s.reads == nil {
		return
	}
	s.reads.mu.Lock()
	defer s.reads.mu.Unlock()
	if s.reads.other == nil {
		s.reads.other = map[string]bool{}
	}
	s.reads.other[part] = true
}

// Keys, Prefixes and Other list what was read, sorted.
func (l *ReadLog) Keys() []string     { return l.list(func() map[string]bool { return l.keys }) }
func (l *ReadLog) Prefixes() []string { return l.list(func() map[string]bool { return l.prefixes }) }
func (l *ReadLog) Other() []string    { return l.list(func() map[string]bool { return l.other }) }

func (l *ReadLog) list(m func() map[string]bool) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Sorted(maps.Keys(m()))
}
