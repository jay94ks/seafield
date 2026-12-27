// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// What a source answers about a start that is due. A start is made only on
// startReady, so a wait is no try.
type startAnswerKind uint8

const (
	startReady startAnswerKind = iota
	startWait
	startStop    // it stays stopped by its own rule
	startPending // the answer is not there yet
)

type startAnswer struct {
	Kind startAnswerKind
	// Waits are what wait_for waits for, as app/service.
	Waits []string
	// Why is what an exit check said: why it waits or stays stopped, or why
	// it gave no answer and the plain tries run.
	Why string
	// Unanswered is the service (app/service) a waiting exit check had no
	// answer from.
	Unanswered string
	// HandOver: a stopped service that something else needs.
	HandOver bool
	// Again is when to ask again (Unix seconds).
	Again int64
	// Released: why a waiting start is made without what it waited for.
	Released string
}

const (
	// startSpread is the most a start is put off once what it waited for is
	// there, so that all that waited do not start at once.
	startSpread = 5
	// startWaitLook is how often a waiting start looks again; a change of the
	// target's observation also wakes it.
	startWaitLook = 15

	eventCodeStartWaiting   = "START_WAITING"
	eventCodeStartWaitEnded = "START_WAIT_ENDED"
	eventCodeStartStopped   = "START_STOPPED"

	// exitSaysWait starts the Why of a start its exit check holds back.
	exitSaysWait = "its exit check says wait"
)

// waitingStart is one waiting Task, of this server or another.
type waitingStart struct {
	Task    string
	Service string // app/service
	Waits   []string
}

// cycleStarts reports whether self starts although it waits: what it waits
// for waits, through others, for self, nothing on the way is missing for
// another reason, and self has the smallest key of that ring. Without it two
// services that wait for each other never start.
func cycleStarts(self waitingStart, waiting map[string][]waitingStart) bool {
	reach := func(from []string) (map[string]bool, bool) {
		seen := map[string]bool{}
		next := slices.Clone(from)
		for len(next) > 0 {
			s := next[0]
			next = next[1:]
			if seen[s] {
				continue
			}
			seen[s] = true
			rows := waiting[s]
			if s == self.Service {
				rows = []waitingStart{self}
			}
			if len(rows) == 0 {
				return seen, false // down, and not waiting itself
			}
			for _, row := range rows {
				next = append(next, row.Waits...)
			}
		}
		return seen, true
	}
	seen, closed := reach(self.Waits)
	if !closed || !seen[self.Service] {
		return false
	}
	for s := range seen {
		if back, _ := reach(waitsOfAll(waiting[s])); s != self.Service && back[self.Service] {
			for _, row := range waiting[s] {
				if row.Task < self.Task {
					return false
				}
			}
		}
	}
	return true
}

func waitsOfAll(rows []waitingStart) []string {
	var out []string
	for _, row := range rows {
		out = append(out, row.Waits...)
	}
	return out
}

func startDelayOf(task string) int64 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(task))
	return int64(h.Sum32() % (startSpread + 1))
}

// waitAnswer is what the wait_for entries of w say now.
func (r *Runtime) waitAnswer(ctx context.Context, v cluster.View, apps control.Apps, w control.AppTaskWork) startAnswer {
	var unmet []string
	now := uint64(time.Now().Unix())
	for _, e := range w.Waits {
		healthy := e.Condition == deployment.WaitForHealthy
		if !apps.ServiceAvailable(w.Tenant, e.App, e.Target, healthy, now, r.startServerLost, r.stoppedByEngine) {
			unmet = append(unmet, e.App+"/"+e.Target)
		}
	}
	if len(unmet) == 0 {
		return startAnswer{Kind: startReady}
	}
	self := waitingStart{Task: w.Target.Instance, Service: w.App + "/" + w.Target.Service, Waits: unmet}
	if cycleStarts(self, r.waitingStarts(ctx, v, w.Tenant)) {
		logsub.Changed(logsub.Engine, "start-cycle/"+self.Task, "task %s: %s wait for each other; it has the smallest key and starts first", self.Task, strings.Join(unmet, ", "))
		return startAnswer{Kind: startReady}
	}
	return startAnswer{Kind: startWait, Waits: unmet}
}

// startServerLost reports another server this one has no connection to.
func (r *Runtime) startServerLost(owner [32]byte) bool {
	if owner == r.Identity.Public || owner == r.commandIdentity().Public {
		return false
	}
	_, connected := r.Mesh.ConnectedSince(sfcp.Identity(owner))
	return !connected
}

// waitingStarts lists the tenant's waiting Tasks by app/service, from the
// host reports of the other servers and this server's own records.
func (r *Runtime) waitingStarts(ctx context.Context, v cluster.View, tenant string) map[string][]waitingStart {
	out := map[string][]waitingStart{}
	add := func(app, task string, waits []string) {
		_, _, instance, err := deployment.TaskFromKey(task)
		if err != nil || len(waits) == 0 {
			return
		}
		key := app + "/" + instance.Service
		out[key] = append(out[key], waitingStart{task, key, waits})
	}
	for _, row := range r.startTryRows() {
		if row.Tenant == tenant && row.WaitingSince != 0 {
			add(row.App, row.Task, splitWaits(row.Waits))
		}
	}
	reports, err := r.storedNodeObservations(ctx, v)
	if err != nil {
		logsub.Changed(logsub.Engine, "start-wait/reports", "start waits of other servers cannot be read: %v", err)
		return out
	}
	for _, report := range reports {
		if report.Host == nil || report.Host.StartTries == nil {
			continue
		}
		for _, row := range report.Host.StartTries.Rows {
			if row.Tenant == tenant {
				add(row.App, row.Task, row.Waits)
			}
		}
	}
	return out
}

// exitStartAnswer asks the exit check of the ended container. It never waits
// for the script: until the answer is there the start is pending.
func (r *Runtime) exitStartAnswer(ctx context.Context, w control.AppTaskWork, seen startSeen) startAnswer {
	now := time.Now()
	row, _ := r.startTryOf(seen.Native)
	if row.ReadyAt != 0 || row.Answered {
		// It said ready; the start only waits its turn or is made again.
		return startAnswer{Kind: startReady, Why: row.Why}
	}
	if row.AskAt > now.Unix() {
		return startAnswer{Kind: startWait, Why: row.Why, Unanswered: row.Unanswered, Again: row.AskAt}
	}
	first := row.FirstExit
	if first == 0 {
		first = seen.ExitedAt / int64(time.Second)
	}
	facts := contract.ExitFacts{Code: seen.ExitCode, OOMKilled: seen.OOM, UptimeMilli: max(0, (seen.ExitedAt-seen.Started)/int64(time.Millisecond)), Attempt: int(row.Tries), FirstExitAtMilli: first * 1000}
	ask := r.askExit
	if r.exitAskHook != nil {
		ask = r.exitAskHook
	}
	answer, done := ask(ctx, w.Target.Instance, w.Target.Generation, w.Target.Revision, facts)
	if !done {
		return startAnswer{Kind: startPending, Again: now.Unix() + 2}
	}
	return exitStartOf(answer, w.Exposed, now.Unix())
}

// exitStartOf turns an exit check's answer into what the start does.
func exitStartOf(a exitAnswer, exposed bool, now int64) startAnswer {
	switch a.Answer {
	case exitReady:
		return startAnswer{Kind: startReady}
	case exitWait:
		why, unanswered := exitSaysWait, ""
		if a.Seen.LastFailed.Service != "" {
			unanswered = a.Seen.LastFailed.App + "/" + a.Seen.LastFailed.Service
		}
		if a.Seen.Denied != "" {
			why += " (" + a.Seen.Denied + ")"
		} else if unanswered != "" {
			why += " (" + unanswered + " did not answer)"
		}
		return startAnswer{Kind: startWait, Why: cutText(why, observability.MaxStartTryWhy), Unanswered: unanswered, Again: now + max(5, int64(a.Interval/time.Second))}
	case exitStop:
		return startAnswer{Kind: startStop, Why: "stopped by its exit check", HandOver: exposed}
	}
	return startAnswer{Kind: startReady, Why: cutText("no answer from its exit check: "+a.Reason, observability.MaxStartTryWhy)}
}

func splitWaits(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, " ")
}

// waitsFor is what a waiting row waits for, for people.
func (t startTry) waitsFor() string {
	if t.Waits != "" {
		return t.Waits
	}
	return "its exit check" + strings.TrimPrefix(t.Why, exitSaysWait)
}

// applyStartAnswer turns a due start into what the answer allows, keeping the
// wait in row. It reports whether to start now.
func applyStartAnswer(row *startTry, a startAnswer, task string, now int64) (start bool, wakeAt int64, began, ended bool) {
	switch a.Kind {
	case startPending:
		return false, a.Again, false, false
	case startWait:
		began = row.WaitingSince == 0
		if began {
			row.WaitingSince = now
		}
		row.Waits, row.ReadyAt, row.Why, row.AskAt = strings.Join(a.Waits, " "), 0, a.Why, a.Again
		row.Unanswered, row.Answered = a.Unanswered, false
		if a.Again == 0 {
			return false, now + startWaitLook, began, false
		}
		return false, a.Again, began, false
	case startStop:
		row.Kept, row.Why = true, a.Why
		row.WaitingSince, row.Waits, row.ReadyAt, row.AskAt = 0, "", 0, 0
		row.Unanswered = ""
		if a.HandOver {
			row.HandedOver = now
		}
		return false, 0, false, false
	}
	row.Why, row.AskAt, row.Unanswered = a.Why, 0, ""
	if row.WaitingSince == 0 {
		row.Answered = true
		return true, 0, false, false
	}
	if row.ReadyAt == 0 {
		row.ReadyAt = now + startDelayOf(task)
	}
	if now < row.ReadyAt {
		return false, row.ReadyAt, false, false
	}
	// After wait_for the tries count from this start, not from the ones before
	// the wait. A script that says wait does not give the tries back: the time
	// of the tries stands still while it waits.
	if row.Waits != "" {
		row.T0, row.Slot, row.Tries = 0, 1, 0
	} else if row.T0 != 0 {
		row.T0 += now - row.WaitingSince
	}
	row.Answered = true
	row.WaitingSince, row.Waits, row.ReadyAt = 0, "", 0
	return true, 0, false, true
}

// appendStartWait records that a wait began or ended. An event that cannot be
// recorded changes nothing about the start.
func (r *Runtime) appendStartWait(row startTry, code, waits string, at int64) {
	if r.events == nil || r.reports == nil {
		return
	}
	raw, err := r.reports.GetBounded(dockerOwnerKey(row.Native), 4096)
	if err == nil {
		var owner dockerEventOwner
		if owner, err = schema.Decode[dockerEventOwner](raw); err == nil {
			event := eventlog.Event{Kind: "task-start-waiting", Scope: "app", At: uint64(at) * 1000, Target: owner.Target, Detail: eventlog.Detail{Code: code, Reason: waits}}
			_, err = r.events.Append(fmt.Sprintf("start-wait/%s/%d/%s", row.Native, at, code), event, uint64(time.Now().UnixMilli()))
		}
	}
	if err != nil {
		logsub.Warnf(logsub.Engine, "task %s: its wait cannot be recorded as an event: %v", row.Task, err)
	}
}
