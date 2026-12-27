// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A container the engine stopped while it ran (engine_stopped.go) is started
// at T0, its first start after that, and again at T0+5 min and T0+10 min if
// it is stopped then with a code other than 0. A
// try is due only for a container that was already stopped at that moment.
// Stopped with a code other than 0 after the last moment, up to T0+15 min, it
// is handed over to the automatic response once, and nothing more is done. A
// container that runs at T0+15 min or ends with 0 is forgotten; so is one
// that someone else started, stopped or deployed again.
//
// The record is node-local (reports DB), never Raft.
const startTriesKey = "engine-events/start-tries"

const (
	startTryInterval = 5 * time.Minute
	startTryWindow   = 15 * time.Minute
	// lastStartTrySlot is the number of the last due moment after T0.
	lastStartTrySlot = 2
	maxStartTries    = maxEngineStopped
)

type startTry struct {
	Native, Tenant, App, Task string
	// Standalone is the name of a standalone container, else "".
	Standalone   string `json:",omitempty"`
	Node         string
	Registration [32]byte
	// From is the start (Unix ns) of the stopped container whose new start
	// was asked for and is not seen yet; 0 once seen. Started is the start
	// this record last saw, ours.
	From, Started int64
	// T0 is when the first try started the container (Unix seconds).
	T0 int64
	// Tries counts the starts that started the container. Slot is the next
	// due moment to judge: T0 + Slot*5 min.
	Tries, Slot uint8
	ExitCode    int
	// HandedOver is when it was handed over (Unix seconds), 0 before.
	HandedOver int64
	// EventPending: handed over, and the event waits for app-start-tries.
	EventPending bool `json:",omitempty"`
	// WaitingSince is when the due start began to wait (Unix seconds), 0 while
	// it does not; Waits are what it waits for, space separated; ReadyAt is
	// when it starts once that is there.
	WaitingSince int64  `json:",omitempty"`
	Waits        string `json:",omitempty"`
	ReadyAt      int64  `json:",omitempty"`
	// OOM: the end before the last start was for memory.
	OOM bool `json:",omitempty"`
	// Ended: the container ended on its own, the engine did not stop it.
	Ended bool `json:",omitempty"`
	// Why is what the exit check said (startAnswer.Why), AskAt when it is
	// asked again, FirstExit the first end of this container (Unix seconds),
	// Kept that it stays stopped by its own rule.
	Why       string `json:",omitempty"`
	AskAt     int64  `json:",omitempty"`
	FirstExit int64  `json:",omitempty"`
	Kept      bool   `json:",omitempty"`
	// Unanswered is the service (app/service) a waiting exit check had no
	// answer from, Answered that the start was allowed and is not made yet.
	Unanswered string `json:",omitempty"`
	Answered   bool   `json:",omitempty"`
	// Taken: the web took this hand-over over. Memory only: after a restart
	// of sfcd nobody has, and the web says so again.
	Taken bool `json:"-"`
}

type startTries struct {
	Schema int
	Rows   map[string]startTry // by container ID
}

// startSeen is what a pass sees of one container.
type startSeen struct {
	Native, Tenant, App, Task, Standalone, Node string
	Registration                                [32]byte
	Started, ExitedAt                           int64 // Unix ns
	Exited                                      bool
	ExitCode                                    int
	// Stopped is set while the engine's mark is on it: the engine stopped it
	// and it has not started since.
	Stopped bool
	// Controlled is set once a user stopped or restarted it after T0.
	Controlled bool
	// Ordinary: an end with a code other than 0 is tried too, not only a stop
	// by the engine (the Task has wait_for).
	Ordinary bool
	// OOM: it ended for memory. Only read when Ordinary.
	OOM bool
}

type startVerdict struct {
	// Start: ask for its start now. HandOver: hand it over now.
	Start, HandOver bool
	// WakeAt is the next moment to look again (Unix seconds), 0 for none.
	WakeAt int64
}

// judgeStartTry applies the rule to one container. row is nil when nothing is
// kept for it; the returned row is nil when nothing is to be kept.
func judgeStartTry(row *startTry, c startSeen, now int64, times ...startTimes) (*startTry, startVerdict) {
	at := defaultStartTimes
	if len(times) > 0 {
		at = times[0]
	}
	var v startVerdict
	if row != nil && (row.Registration != c.Registration || c.Controlled) {
		row = nil
	}
	// While it runs, a mark is one whose start is not processed yet, or the
	// report is the one before the stop: the exit decides.
	if c.Stopped && c.Exited {
		// A new engine stop starts the count afresh; the stop whose start is
		// still being asked for keeps it.
		if row == nil || row.From != c.Started {
			row = newStartTry(c)
		}
		row.From, row.ExitCode = c.Started, c.ExitCode
		v.Start = true
		return row, v
	}
	if row == nil {
		if !c.Ordinary || !c.Exited || c.ExitCode == 0 || c.Controlled {
			return nil, v // it ended on its own
		}
		row = newStartTry(c)
		row.From, row.ExitCode, row.Ended = c.Started, c.ExitCode, true
		v.Start = true
		return row, v
	}
	next := *row
	row = &next
	switch {
	case (row.WaitingSince != 0 || row.Kept) && c.Started > row.From:
		return nil, v // someone else started it while it waited or stayed stopped
	case row.From != 0 && c.Started > row.From:
		// The start we asked for started it.
		row.Started, row.From, row.Answered = c.Started, 0, false
		if row.Tries < 255 {
			row.Tries++
		}
		if row.T0 == 0 {
			row.T0 = c.Started / int64(time.Second)
		}
	case row.From != 0 && c.Started == row.From:
		// Still the same stop: the start was not made. It is not a try, and
		// keeps its own delays (the reducer's).
		v.Start = c.Exited
		return row, v
	case c.Started > row.Started:
		return nil, v // someone else started it
	case c.Started < row.Started:
		return row, v // an older view
	}
	end := row.T0 + at.window
	if !c.Exited {
		if now >= end {
			return nil, v
		}
		v.WakeAt = end
		return row, v
	}
	if c.ExitCode == 0 {
		return nil, v
	}
	row.ExitCode = c.ExitCode
	if row.HandedOver != 0 {
		return row, v
	}
	exited := c.ExitedAt / int64(time.Second)
	moment := func(slot uint8) int64 { return row.T0 + int64(slot)*at.every }
	for row.Slot <= lastStartTrySlot && exited > moment(row.Slot) {
		row.Slot++ // it ran at that moment
	}
	if c.OOM && row.OOM && row.Slot <= lastStartTrySlot {
		row.HandedOver = now // memory again: another start cannot help
		v.HandOver = true
		return row, v
	}
	if row.Slot <= lastStartTrySlot {
		if now < moment(row.Slot) {
			v.WakeAt = moment(row.Slot)
			return row, v
		}
		// Moments that passed unjudged (sfcd was down) make one try.
		for row.Slot <= lastStartTrySlot && now >= moment(row.Slot) {
			row.Slot++
		}
		row.From, row.OOM = c.Started, c.OOM
		v.Start = true
		return row, v
	}
	if exited > end {
		return nil, v // a later crash is an ordinary one
	}
	row.HandedOver = now
	v.HandOver = true
	return row, v
}

func newStartTry(c startSeen) *startTry {
	return &startTry{FirstExit: c.ExitedAt / int64(time.Second), Native: c.Native, Tenant: c.Tenant, App: c.App, Task: c.Task, Standalone: c.Standalone, Node: c.Node, Registration: c.Registration, Slot: 1, OOM: c.OOM}
}

func (r *Runtime) loadStartTriesLocked() startTries {
	if r.startTries != nil {
		return *r.startTries
	}
	out := startTries{Schema: 1}
	if r.reports != nil {
		raw, err := r.reports.GetBounded(startTriesKey, 1024*maxStartTries)
		if err == nil {
			if got, err := schema.Decode[startTries](raw); err == nil {
				out = got
			}
		} else if !errors.Is(err, storage.ErrMissing) {
			logsub.Warnf(logsub.Engine, "start tries: read: %v", err)
		}
	}
	if out.Rows == nil {
		out.Rows = map[string]startTry{}
	}
	r.startTries = &out
	return out
}

// startTryOf is the record of container native.
func (r *Runtime) startTryOf(native string) (startTry, bool) {
	r.startTriesMu.Lock()
	defer r.startTriesMu.Unlock()
	row, ok := r.loadStartTriesLocked().Rows[native]
	return row, ok
}

// keepStartTry stores row for native, or drops the record when row is nil.
// Nothing is written when it did not change.
func (r *Runtime) keepStartTry(native string, row *startTry) {
	r.startTriesMu.Lock()
	defer r.startTriesMu.Unlock()
	log := r.loadStartTriesLocked()
	old, ok := log.Rows[native]
	switch {
	case row == nil && !ok, row != nil && ok && old == *row:
		return
	case row == nil:
		log.Rows = maps.Clone(log.Rows)
		delete(log.Rows, native)
	default:
		log.Rows = maps.Clone(log.Rows)
		log.Rows[native] = *row
		for len(log.Rows) > maxStartTries {
			delete(log.Rows, oldestStartTry(log.Rows))
		}
	}
	r.startTries = &log
	if r.reports == nil {
		return
	}
	raw, err := json.Marshal(log)
	if err == nil {
		err = r.reports.Write(map[string][]byte{startTriesKey: raw})
	}
	if err != nil {
		logsub.Warnf(logsub.Engine, "start tries: write: %v", err)
	}
}

func oldestStartTry(rows map[string]startTry) string {
	keys := slices.Sorted(maps.Keys(rows))
	return slices.MinFunc(keys, func(a, b string) int { return int(rows[a].T0 - rows[b].T0) })
}

// takeStartHandover marks the hand-over q names as taken by the web. A
// hand-over that is over, or an older one than the row's, marks nothing and
// is still answered. false: q names another server.
func (r *Runtime) takeStartHandover(q api.WebHandover) bool {
	if r.installation == nil || q.Node != r.installation.record.Root.Self.ID {
		return false
	}
	r.markStartHandover(q)
	return true
}

func (r *Runtime) markStartHandover(q api.WebHandover) {
	r.startTriesMu.Lock()
	defer r.startTriesMu.Unlock()
	log := r.loadStartTriesLocked()
	for native, row := range log.Rows {
		name := row.App
		if row.Standalone != "" {
			name = row.Standalone
		}
		if row.Tenant != q.Tenant || name != q.App || row.Task != q.Target || row.HandedOver == 0 || row.Taken || q.At != 0 && q.At != uint64(row.HandedOver)*1000 {
			continue
		}
		row.Taken = true
		log.Rows = maps.Clone(log.Rows)
		log.Rows[native] = row
	}
	r.startTries = &log
}

// startTryRows is every record, by container ID.
func (r *Runtime) startTryRows() map[string]startTry {
	r.startTriesMu.Lock()
	defer r.startTriesMu.Unlock()
	return r.loadStartTriesLocked().Rows
}

// eventCodeStartTry marks a task-exited event of a container between its
// first try and its hand-over, so the web's exit rule does not count it.
const eventCodeStartTry = "START_TRY"

const eventCodeStartGaveUp = "START_TRIES_EXHAUSTED"

// startTimes is the time between two tries and after the first one until
// the hand-over, in seconds.
type startTimes struct{ every, window int64 }

var defaultStartTimes = startTimes{int64(startTryInterval / time.Second), int64(startTryWindow / time.Second)}

func (r *Runtime) startTimes() startTimes {
	if t := r.shortStartTimes.Load(); t != nil {
		return *t
	}
	return defaultStartTimes
}

// ShortenStartTries makes the tries of a stopped container every apart,
// handed over up to window after the first. For tests, which cannot wait the
// real minutes; no configuration sets it.
func (r *Runtime) ShortenStartTries(every, window time.Duration) {
	r.shortStartTimes.Store(&startTimes{int64(every / time.Second), int64(window / time.Second)})
}

// maxHeldGiveUp is how long a hand-over waits for app-start-tries.
const maxHeldGiveUp = 24 * time.Hour

func (r *Runtime) betweenStartTries(native string, nano int64) bool {
	row, ok := r.startTryOf(native)
	return ok && (row.HandedOver == 0 || nano/int64(time.Second) <= row.HandedOver)
}

// startSeenOf is what the rule needs to know about container t.
func (r *Runtime) startSeenOf(apps control.Apps, t containerops.Target, registration [32]byte, exited bool, code int, exitedAt int64) startSeen {
	c := startSeen{Native: t.NativeID, Tenant: t.Tenant, App: t.App, Task: t.Instance, Standalone: t.Standalone, Node: t.Node, Registration: registration, Exited: exited, ExitCode: code, ExitedAt: exitedAt, Stopped: r.stoppedByEngine(t.NativeID)}
	if at, err := time.Parse(time.RFC3339Nano, t.StartedAt); err == nil {
		c.Started = at.UnixNano()
	}
	if row, ok := r.startTryOf(t.NativeID); ok && row.T0 > 0 {
		c.Controlled = apps.UserControlledSince(r.Identity.Public, t.Instance, row.T0)
	}
	return c
}

// stepStartTry judges one container, keeps its record and hands it over when
// that is due. It reports whether to ask for its start now. It is the one
// place that decides about an ended container: a source such as wait_for only
// answers whether a due start may be made (answer, nil for none).
func (r *Runtime) stepStartTry(c startSeen, answer ...func() startAnswer) bool {
	var row *startTry
	old, had := r.startTryOf(c.Native)
	if had {
		held := old
		row = &held
	}
	now := time.Now().Unix()
	row, v := judgeStartTry(row, c, now, r.startTimes())
	if row != nil && row.Kept {
		v.Start, v.HandOver, v.WakeAt = false, false, 0
	}
	var began, ended, stopped bool
	var released string
	var waits string
	var since int64
	if v.Start && row != nil {
		waits, since = row.waitsFor(), row.WaitingSince
		a := startAnswer{}
		if len(answer) > 0 && answer[0] != nil {
			a = answer[0]()
		}
		released = a.Released
		v.Start, v.WakeAt, began, ended = applyStartAnswer(row, a, c.Task, now)
		if a.Kind == startStop {
			logsub.Warnf(logsub.Engine, "task %s: its exit check says it stays stopped", c.Task)
			v.HandOver, stopped = a.HandOver, !a.HandOver
		}
		if began {
			waits, since = row.waitsFor(), row.WaitingSince
			logsub.Infof(logsub.Engine, "task %s: its start waits for %s", c.Task, waits)
		}
		if ended {
			logsub.Infof(logsub.Engine, "task %s: what it waited for (%s) is there after %ds", c.Task, waits, now-since)
		}
	}
	if v.HandOver {
		row.EventPending = true
		logsub.Warnf(logsub.Engine, "task %s: stopped with code %d after %d of 3 starts; handing it over to the automatic response", c.Task, row.ExitCode, row.Tries)
	}
	if had && row == nil {
		logsub.Infof(logsub.Engine, "task %s: its starts are no longer counted (tries %d, asked from %d, last start %d; now started %d, exited %t code %d at %d, marked %t, user control %t, same registration %t)", c.Task, old.Tries, old.From, old.Started, c.Started, c.Exited, c.ExitCode, c.ExitedAt, c.Stopped, c.Controlled, old.Registration == c.Registration)
	}
	r.keepStartTry(c.Native, row)
	if began {
		r.appendStartWait(*row, eventCodeStartWaiting, "waits for "+waits, since)
	}
	switch {
	case ended && released != "":
		r.appendStartWait(*row, eventCodeStartWaitEnded, released, now)
	case ended:
		r.appendStartWait(*row, eventCodeStartWaitEnded, "what it waited for is there: "+waits, now)
	case had && old.WaitingSince != 0 && (row == nil || row.WaitingSince == 0):
		why := "started by a user"
		switch {
		case row != nil && row.Kept:
			why = "its exit check says it stays stopped"
		case old.Registration != c.Registration:
			why = "replaced by a deploy"
		case c.Controlled:
			why = "stopped or restarted by a user"
		}
		r.appendStartWait(old, eventCodeStartWaitEnded, why, now)
	}
	if stopped {
		r.appendStartWait(*row, eventCodeStartStopped, row.Why, now)
	}
	if v.HandOver {
		r.sendHeldGiveUps()
	}
	if v.WakeAt > 0 {
		r.wakeAt(uint64(v.WakeAt))
	}
	return v.Start
}

func (r *Runtime) logStartTry(task, native string) {
	row, _ := r.startTryOf(native)
	why := "the engine stopped it while it ran"
	if !r.stoppedByEngine(native) {
		why = "it ended with a code other than 0"
	}
	logsub.Infof(logsub.Engine, "task %s: %s; starting it again (try %d of 3)", task, why, row.Tries+1)
}

// whyStays says why an exited container is not started now.
func (r *Runtime) whyStays(native string) string {
	row, ok := r.startTryOf(native)
	switch {
	case !ok:
		return "the engine did not report that it stopped it, so it ended on its own"
	case row.HandedOver != 0 && !row.Kept:
		return "its starts after the engine stopped it did not keep it up; it was handed over"
	case row.WaitingSince != 0:
		return "it waits for " + row.waitsFor()
	case row.Kept:
		return "its exit check says it stays stopped"
	default:
		return "the next try after the engine stopped it is not due yet"
	}
}

// pruneStartTries drops the records of containers that are gone, or whose app
// is down or deployed again.
func (r *Runtime) pruneStartTries(tasks []control.AppTaskWork, alone []control.StandaloneWork) {
	rows := r.startTryRows()
	if len(rows) == 0 {
		return
	}
	current := map[string][32]byte{}
	for _, w := range tasks {
		current[w.Target.NativeID] = w.Registration
	}
	for _, w := range alone {
		if w.Target != nil && w.Metadata.Desired == "running" {
			current[w.Target.NativeID] = w.Registration
		}
	}
	for native, row := range rows {
		if registration, ok := current[native]; !ok || registration != row.Registration {
			logsub.Infof(logsub.Engine, "task %s: its starts after the engine stopped it are forgotten: the app is down, deployed again or the container is gone", row.Task)
			r.keepStartTry(native, nil)
			if row.WaitingSince != 0 {
				why := "removed: the app is down or the container is gone"
				if ok {
					why = "replaced by a deploy"
				}
				r.appendStartWait(row, eventCodeStartWaitEnded, why, time.Now().Unix())
			}
		}
	}
}

// sendHeldGiveUps records the task-start-gave-up events that are due, once
// every member can read them (buildinfo.AppStartTriesV1).
func (r *Runtime) sendHeldGiveUps() {
	if r.events == nil || r.reports == nil || !r.Engine().ClusterFeatures().Has(buildinfo.AppStartTriesV1) {
		return
	}
	for native, row := range r.startTryRows() {
		if !row.EventPending {
			continue
		}
		row.EventPending = false
		if time.Since(time.Unix(row.HandedOver, 0)) > maxHeldGiveUp {
			logsub.Warnf(logsub.Engine, "task %s: its hand-over is older than %s and is not sent", row.Task, maxHeldGiveUp)
			r.keepStartTry(native, &row)
			continue
		}
		if err := r.appendGiveUp(row); err != nil {
			logsub.Changed(logsub.Engine, "start-gave-up/"+native, "task %s: its hand-over event cannot be recorded yet: %v", row.Task, err)
			continue
		}
		r.keepStartTry(native, &row)
	}
}

// giveUpReason is what the hand-over event says: the tries made and, with an
// exit check, what it said last.
func giveUpReason(row startTry) string {
	reason := fmt.Sprintf("tries=%d", row.Tries)
	if row.Why != "" {
		reason += "; " + row.Why
	}
	return reason
}

// appendGiveUp records row's hand-over with the target its exit events have.
func (r *Runtime) appendGiveUp(row startTry) error {
	raw, err := r.reports.GetBounded(dockerOwnerKey(row.Native), 4096)
	if err != nil {
		return err
	}
	owner, err := schema.Decode[dockerEventOwner](raw)
	if err != nil {
		return err
	}
	code := row.ExitCode
	event := eventlog.Event{Kind: "task-start-gave-up", Scope: "app", At: uint64(row.HandedOver) * 1000, Target: owner.Target, Detail: eventlog.Detail{Code: eventCodeStartGaveUp, ExitCode: &code, Reason: giveUpReason(row)}}
	_, err = r.events.Append(fmt.Sprintf("start-gave-up/%s/%d", row.Native, row.T0), event, uint64(time.Now().UnixMilli()))
	return err
}

// startTryReport is what this server's host report says about its tries:
// handed-over ones first, then the next due. nil when there are none.
func startTryReport(rows map[string]startTry, times ...startTimes) *observability.StartTries {
	at := defaultStartTimes
	if len(times) > 0 {
		at = times[0]
	}
	var out []observability.StartTry
	for _, row := range rows {
		if row.Tries == 0 && row.WaitingSince == 0 && !row.Kept {
			continue
		}
		t := observability.StartTry{Tenant: row.Tenant, App: row.App, Task: row.Task, Node: row.Node, Tries: min(row.Tries, 3), HandedOver: row.HandedOver != 0, Waits: splitWaits(row.Waits), Why: row.Why, Unanswered: row.Unanswered, Stopped: row.Kept, Taken: row.Taken && row.HandedOver != 0}
		if row.WaitingSince != 0 {
			t.WaitingSince = uint64(row.WaitingSince)
		}
		if !t.HandedOver && !row.Kept && row.WaitingSince == 0 && row.Slot <= lastStartTrySlot {
			t.Next = uint64(row.T0 + int64(row.Slot)*at.every)
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil
	}
	rank := func(t observability.StartTry) uint64 {
		switch {
		case t.HandedOver:
			return 0
		case t.Next != 0:
			return t.Next
		}
		return math.MaxUint64
	}
	slices.SortFunc(out, func(a, b observability.StartTry) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		return cmp.Compare(a.Task, b.Task)
	})
	return &observability.StartTries{Total: len(out), Rows: out[:min(len(out), observability.MaxStartTries)]}
}
