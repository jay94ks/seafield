// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"fmt"
	"os"
	"sort"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// releaseThreshold is the journal size from which an operation carries a
// release: well before the 256 limit, so the operation that releases always
// has a slot.
const releaseThreshold = 192

// JournalNotice, when set, receives the one-line notes the journal makes
// about itself (auto-prune, release, a full journal). No operation content.
var JournalNotice func(string)

func noteJournal(format string, args ...any) {
	if JournalNotice != nil {
		JournalNotice(fmt.Sprintf(format, args...))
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
// Unsettled records are never listed.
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
	if err != nil {
		return nil
	}
	seen := make([]releaseRecord, len(records))
	for i, rec := range records {
		seen[i] = releaseRecordOf(rec.Operation, rec.Result != nil)
	}
	ids := chooseReleasable(seen, epoch)
	if len(ids) != 0 {
		noteJournal("%d settled operations of %d are released from the cluster ledger by the next operation", len(ids), len(records))
	}
	return ids
}

// releaseRecord is what the choice of released requests reads of a request.
type releaseRecord struct {
	id      string
	at      int64
	epoch   uint64
	settled bool
	// kept: a logout, or a request that itself released others.
	kept bool
}

func releaseRecordOf(op control.UserOperation, settled bool) releaseRecord {
	return releaseRecord{id: op.RequestID, at: op.At, epoch: op.Epoch, settled: settled, kept: op.SelfLogout() || len(op.Release) != 0}
}

// chooseReleasable lists, oldest first and at most state.MaxRelease, the
// settled requests of epoch, once releaseThreshold requests are held.
func chooseReleasable(records []releaseRecord, epoch uint64) []string {
	if len(records) < releaseThreshold {
		return nil
	}
	var settled []releaseRecord
	for _, rec := range records {
		if rec.settled && rec.epoch == epoch && !rec.kept {
			settled = append(settled, rec)
		}
	}
	sort.Slice(settled, func(i, j int) bool {
		a, b := settled[i], settled[j]
		return a.at < b.at || a.at == b.at && a.id < b.id
	})
	if len(settled) > state.MaxRelease {
		settled = settled[:state.MaxRelease]
	}
	ids := make([]string, len(settled))
	for i, rec := range settled {
		ids[i] = rec.id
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
	noteJournal("dropped %d released operations from the local journal", dropped)
}
