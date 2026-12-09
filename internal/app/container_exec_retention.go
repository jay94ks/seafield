// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
)

// Finished user exec records leave the owner's store; running ones never do.
//
// A record whose receipt becomes finished gets a marker in the same commit:
// user-exec-done/<finished unix time, 16 hex>/<record key without prefix>,
// whose value is the intent digest and exit code. Markers sort by finish
// time, so the oldest finished record is the first marker whose record is
// still there. A record leaves 24 hours after it finished, or at once when
// the store is full; its marker stays 30 days as the answer to a status
// query for it ("finished, record expired").
const (
	userExecDonePrefix   = "user-exec-done/"
	userExecKeepFinished = 24 * time.Hour
	userExecKeepMarker   = 30 * 24 * time.Hour
)

var userExecNow = time.Now

func maxUserExecMarkers() int { return 4 * maxUserExecRecords }

type userExecDone struct {
	Schema   uint8
	Intent   [32]byte
	ExitCode int
}

func userExecDoneMarker(row userExecRecord, at time.Time) (string, []byte, error) {
	if row.Receipt.ExitCode == nil {
		return "", nil, containerops.ErrSession
	}
	raw, err := json.Marshal(userExecDone{Schema: 1, Intent: row.Intent.Digest(), ExitCode: *row.Receipt.ExitCode})
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("%s%016x/%s", userExecDonePrefix, max(at.Unix(), 0), strings.TrimPrefix(userExecKey(row.Intent), userExecPrefix)), raw, nil
}

type userExecMarker struct {
	key, record string
	at          time.Time
	done        userExecDone
}

// userExecMarkers reads every marker, oldest first. Caller holds userExecMu.
func (r *Runtime) userExecMarkers() ([]userExecMarker, error) {
	raw, err := r.reports.ScanBounded(userExecDonePrefix, maxUserExecMarkers()+maxUserExecRecords+1, (maxUserExecMarkers()+maxUserExecRecords+1)*640)
	if err != nil {
		return nil, err
	}
	out := make([]userExecMarker, 0, len(raw))
	for key, value := range raw {
		rest := strings.TrimPrefix(key, userExecDonePrefix)
		stamp, record, ok := strings.Cut(rest, "/")
		at, err := strconv.ParseInt(stamp, 16, 64)
		done, decodeErr := schema.Decode[userExecDone](value)
		if !ok || len(stamp) != 16 || err != nil || decodeErr != nil || done.Schema != 1 {
			// Not one this node wrote: leave it alone, never act on it.
			continue
		}
		out = append(out, userExecMarker{key: key, record: userExecPrefix + record, at: time.Unix(at, 0), done: done})
	}
	slices.SortFunc(out, func(a, b userExecMarker) int { return strings.Compare(a.key, b.key) })
	return out, nil
}

// makeUserExecRoom drops finished records a day old and expired markers,
// then, if the store is still full, the oldest finished record. With no
// finished record to drop it refuses with ExecRecordsFullError. Caller
// holds userExecMu.
func (r *Runtime) makeUserExecRoom(now time.Time) error {
	sizes, err := r.reports.SizesBounded(userExecPrefix, maxUserExecRecords+1, (maxUserExecRecords+1)*512)
	if err != nil {
		return containerops.ErrLimit
	}
	markers, err := r.userExecMarkers()
	if err != nil {
		return containerops.ErrLimit
	}
	if len(sizes) >= maxUserExecRecords && !slices.ContainsFunc(markers, func(m userExecMarker) bool { _, ok := sizes[m.record]; return ok }) {
		// Finished records stored before markers existed: give them one.
		if markers, err = r.markFinishedUserExecs(sizes, markers); err != nil {
			return containerops.ErrLimit
		}
	}
	drop := map[string][]byte{}
	records := len(sizes)
	// holds reports whether the record a marker names is still that exec
	// (finished, as the marker says). An ID reused after its record left
	// is another exec, which the marker never touches.
	holds := func(m userExecMarker) bool {
		if _, stored := sizes[m.record]; !stored || hasKey(drop, m.record) {
			return false
		}
		raw, err := r.reports.GetBounded(m.record, maxUserExecRecordBytes)
		if err != nil {
			return false
		}
		row, err := schema.Decode[userExecRecord](raw)
		return err == nil && row.Intent.Digest() == m.done.Intent && row.Receipt.Phase == containerops.ExecFinished
	}
	finished := holds
	kept := 0
	for i := len(markers) - 1; i >= 0; i-- {
		// Newest first, so the marker cap keeps the newest answers.
		m := markers[i]
		if holds(m) {
			if now.Sub(m.at) < userExecKeepFinished {
				kept++
				continue
			}
			drop[m.record] = nil
			records--
		}
		if now.Sub(m.at) >= userExecKeepMarker || kept >= maxUserExecMarkers() {
			drop[m.key] = nil
			continue
		}
		kept++
	}
	for _, m := range markers {
		if records < maxUserExecRecords {
			break
		}
		if finished(m) {
			drop[m.record] = nil
			records--
		}
	}
	if len(drop) > 0 {
		if err = r.reports.Write(drop); err != nil {
			r.userExecStoreFailed = true
			return err
		}
	}
	if records >= maxUserExecRecords {
		// No finished record is left to drop: all of them are running, or
		// their end is not known yet.
		return &containerops.ExecRecordsFullError{Running: records}
	}
	return nil
}

func hasKey(m map[string][]byte, key string) bool { _, ok := m[key]; return ok }

// markFinishedUserExecs writes a marker, dated long ago, for each stored
// finished record without one. Caller holds userExecMu.
func (r *Runtime) markFinishedUserExecs(sizes map[string]uint64, markers []userExecMarker) ([]userExecMarker, error) {
	marked := map[string]bool{}
	for _, m := range markers {
		marked[m.record] = true
	}
	values := map[string][]byte{}
	for key := range sizes {
		if marked[key] {
			continue
		}
		raw, err := r.reports.GetBounded(key, maxUserExecRecordBytes)
		if err != nil {
			continue
		}
		row, err := schema.Decode[userExecRecord](raw)
		if err != nil || r.validateUserExec(row) != nil || userExecKey(row.Intent) != key || row.Receipt.Phase != containerops.ExecFinished {
			continue
		}
		k, v, err := userExecDoneMarker(row, time.Unix(0, 0))
		if err == nil {
			values[k] = v
		}
	}
	if len(values) == 0 {
		return markers, nil
	}
	if err := r.reports.Write(values); err != nil {
		r.userExecStoreFailed = true
		return nil, err
	}
	return r.userExecMarkers()
}

// userExecStatusRecord is userExecRecord for a status query: an exec whose
// record is gone answers ExecRecordExpiredError when its marker says it
// finished, else the original missing error.
func (r *Runtime) userExecStatusRecord(intent containerops.SessionIntent) (userExecRecord, error) {
	r.userExecMu.Lock()
	defer r.userExecMu.Unlock()
	row, err := r.loadUserExec(intent)
	if err != nil {
		return row, r.expiredUserExec(intent, err)
	}
	return row, nil
}

func (r *Runtime) expiredUserExec(intent containerops.SessionIntent, missing error) error {
	// ErrSession: the ID now names another exec, started after this
	// one's record left.
	if !errors.Is(missing, storage.ErrMissing) && !errors.Is(missing, containerops.ErrSession) || r.reports == nil {
		return missing
	}
	markers, err := r.userExecMarkers()
	if err != nil {
		return missing
	}
	key, digest := userExecKey(intent), intent.Digest()
	for _, m := range markers {
		if m.record == key && m.done.Intent == digest {
			return &containerops.ExecRecordExpiredError{ExitCode: m.done.ExitCode}
		}
	}
	return missing
}
