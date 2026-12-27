// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"fmt"
	"os"
	"sort"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// releaseThreshold is the journal size from which an operation carries a
// release: well before the 256 limit, so the operation that releases always
// has a slot.
const releaseThreshold = operationLimit * 3 / 4

// noteJournal hands the client's journal notes (auto-prune, release, a full
// journal) to Client.JournalNotice. No operation content.
func (c Client) noteJournal(format string, args ...any) {
	if c.JournalNotice != nil {
		c.JournalNotice(fmt.Sprintf(format, args...))
	}
}

func countOperations(names []string) int {
	count := 0
	for _, name := range names {
		if len(name) == 69 && name[len(name)-5:] == ".json" {
			count++
		}
	}
	return count
}

// journalRecords reads the verified records of the profile's journal.
func journalRecords(r *os.Root, c Client, current access.Session) ([]operationRecord, error) {
	dir, err := r.Open(".")
	if err != nil {
		return nil, ErrPrivateState
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, ErrPrivateState
	}
	var out []operationRecord
	for _, name := range names {
		if len(name) != 69 || name[len(name)-5:] != ".json" {
			continue
		}
		var record operationRecord
		if readPrivate(r, name, &record) != nil {
			return nil, ErrPrivateState
		}
		verified, err := readOperation(r, c, current, record.Operation.RequestID)
		if err != nil || operationName(verified.Operation.RequestID) != name {
			return nil, ErrPrivateState
		}
		out = append(out, operationRecord(verified))
	}
	return out, nil
}

func journalCounts(r *os.Root, c Client, current access.Session, epoch uint64) (settled, unsettled int) {
	records, err := journalRecords(r, c, current)
	if err != nil {
		return 0, 0
	}
	for _, rec := range records {
		switch {
		case rec.Result == nil:
			unsettled++
		case rec.Operation.Epoch == epoch:
			settled++
		}
	}
	return settled, unsettled
}

// pruneSettledBefore removes the settled records of an epoch before epoch.
func pruneSettledBefore(r *os.Root, c Client, current access.Session, epoch uint64) (int, error) {
	records, err := journalRecords(r, c, current)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, rec := range records {
		if rec.Result != nil && rec.Operation.Epoch < epoch {
			if r.Remove(operationName(rec.Operation.RequestID)) != nil {
				return removed, ErrPrivateState
			}
			removed++
		}
	}
	return removed, nil
}

// ReleasableOperations lists, oldest first and at most state.MaxRelease, the
// request IDs of this epoch whose results the journal has recorded, once the
// journal holds releaseThreshold records. The next operation names them
// (control.UserOperation.Release) when every voter has state-ledger-release.
// Unsettled records are never listed. An operation that itself carried a
// release is listed once settled like any other: leaving those out kept about
// one record in 32 for good and the journal filled again after some thousands
// of operations.
func ReleasableOperations(home string, c Client, current access.Session, epoch uint64) []string {
	r, err := operationRoot(home, c, current.User, false)
	if err != nil {
		return nil
	}
	defer r.Close()
	unlock, err := lockProfile(r)
	if err != nil {
		return nil
	}
	defer unlock()
	records, err := journalRecords(r, c, current)
	if err != nil || len(records) < releaseThreshold {
		return nil
	}
	var settled []operationRecord
	for _, rec := range records {
		if rec.Result != nil && rec.Operation.Epoch == epoch && !rec.Operation.SelfLogout() {
			settled = append(settled, rec)
		}
	}
	sort.Slice(settled, func(i, j int) bool {
		a, b := settled[i].Operation, settled[j].Operation
		return a.At < b.At || a.At == b.At && a.RequestID < b.RequestID
	})
	if len(settled) > state.MaxRelease {
		settled = settled[:state.MaxRelease]
	}
	ids := make([]string, len(settled))
	for i, rec := range settled {
		ids[i] = rec.Operation.RequestID
	}
	if len(ids) != 0 {
		c.noteJournal("%d settled operations of %d are released from the cluster ledger by the next operation", len(ids), len(records))
	}
	return ids
}

// dropReleased removes the named settled records once the operation that
// released them is applied. An unsettled or unknown one stays.
func dropReleased(r *os.Root, c Client, current access.Session, ids []string) {
	dropped := 0
	for _, id := range ids {
		rec, err := readOperation(r, c, current, id)
		if err != nil || rec.Result == nil {
			continue
		}
		if r.Remove(operationName(id)) == nil {
			dropped++
		}
	}
	c.noteJournal("dropped %d released operations from the local journal", dropped)
}
