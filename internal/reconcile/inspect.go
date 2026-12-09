// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"sort"
	"sync"
)

// openJournals are the journals this process has open, by file path, for
// the read-only diagnostics view (devel/design/diagnostics.md C4, topic
// journal). Nothing here changes a journal.
var openJournals = struct {
	sync.Mutex
	m map[*Journal]string
}{m: map[*Journal]string{}}

func registerJournal(j *Journal, path string) {
	openJournals.Lock()
	openJournals.m[j] = path
	openJournals.Unlock()
}

func unregisterJournal(j *Journal) {
	openJournals.Lock()
	delete(openJournals.m, j)
	openJournals.Unlock()
}

// JournalRow is one resource of one open journal as diagnostics shows it:
// what is wanted, what is applied, what is in flight and who holds it. It
// leaves out every Spec, checkpoint and retirement receipt (they can hold
// native identities and settings); only generations and states are shown.
type JournalRow struct {
	Journal, Key string
	Desired      JournalResource
	// DesiredRevision is the source revision the desired state came from;
	// Retiring an absent generation being retired.
	DesiredRevision uint64 `json:",omitempty"`
	Retiring        uint64 `json:",omitempty"`
	Applied         JournalResource
	Pending         *JournalPending `json:",omitempty"`
	Stopped         bool            `json:",omitempty"`
	// Consumers is how many durable owners hold the applied resource.
	Consumers int `json:",omitempty"`
	// Uncertain says a write of this record may have failed; the journal
	// refuses it until it is reopened.
	Uncertain bool `json:",omitempty"`
}

// JournalResource is a resource without its Spec.
type JournalResource struct {
	Present    bool   `json:",omitempty"`
	Generation uint64 `json:",omitempty"`
}

// JournalPending is the operation in flight.
type JournalPending struct {
	ID         uint64
	Kind       string // apply, remove
	Phase      string // prepared, dispatched, recovery-required, retiring
	Generation uint64 `json:",omitempty"`
}

var kindNames = map[Kind]string{Apply: "apply", Remove: "remove"}
var phaseNames = map[Phase]string{Prepared: "prepared", Dispatched: "dispatched", RecoveryRequired: "recovery-required", Retiring: "retiring"}

// InspectJournals lists the resources of every open journal, sorted by
// journal path and key.
func InspectJournals() []JournalRow {
	openJournals.Lock()
	list := make(map[*Journal]string, len(openJournals.m))
	for j, p := range openJournals.m {
		list[j] = p
	}
	openJournals.Unlock()
	rows := []JournalRow{}
	for j, path := range list {
		rows = append(rows, j.inspect(path)...)
	}
	sort.Slice(rows, func(a, b int) bool {
		if rows[a].Journal != rows[b].Journal {
			return rows[a].Journal < rows[b].Journal
		}
		return rows[a].Key < rows[b].Key
	})
	return rows
}

func (j *Journal) inspect(path string) []JournalRow {
	j.life.RLock()
	defer j.life.RUnlock()
	if j.closed {
		return nil
	}
	j.mu.Lock()
	entries := make(map[string]*journalEntry, len(j.entries))
	for k, e := range j.entries {
		entries[k] = e
	}
	j.mu.Unlock()
	var rows []JournalRow
	for key, e := range entries {
		e.mu.Lock()
		r, failed := e.r, e.failed
		row := JournalRow{Journal: path, Key: key, Uncertain: failed}
		if r.Schema == 1 {
			s := r.State
			row.Desired = JournalResource{Present: s.Desired.Present, Generation: s.Desired.Generation}
			row.DesiredRevision, row.Retiring = s.Desired.Revision, s.Desired.Retiring
			row.Applied = JournalResource{Present: s.Applied.Present, Generation: s.Applied.Generation}
			row.Stopped, row.Consumers = s.Stopped, len(r.Consumers)
			if p := s.Pending; p != nil {
				row.Pending = &JournalPending{ID: p.ID, Kind: kindNames[p.Kind], Phase: phaseNames[p.Phase], Generation: p.Target.Generation}
			}
		}
		e.mu.Unlock()
		if r.Schema == 1 || failed {
			rows = append(rows, row)
		}
	}
	return rows
}
