// SPDX-License-Identifier: Apache-2.0

package wait

import (
	"context"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Result is what one step run returns.
type Result struct {
	// Next is the step's next deadline; zero means none.
	Next time.Time
	// Changed: the run had an outside effect or sent a report, so the
	// steps in After must run too.
	Changed bool
	// Skipped: the step looked and found nothing to do without doing its
	// work (EN1: a drift-only run whose outside state provably did not
	// move). It counts in StepStatus.Skipped instead of Runs.
	Skipped bool
}

type whyKey struct{}

// Why is the sorted list of reasons of the step run ctx belongs to
// ("start", "drift", "safety", "deadline", "retry", "after:…", or a wake
// such as "engine:container"); nil outside a Loop step.
func Why(ctx context.Context) []string {
	why, _ := ctx.Value(whyKey{}).([]string)
	return why
}

// OnlyDrift reports whether the run's one reason is its drift: no event,
// deadline, retry, safety pass or first pass asked for it.
func OnlyDrift(ctx context.Context) bool {
	why := Why(ctx)
	return len(why) == 1 && why[0] == "drift"
}

// Step is one ordered step of a Loop (module-event-loop.md 4–5).
type Step struct {
	Name string
	// On are the reasons to run again (event-wait.md 3).
	On []Source
	// Drift re-checks outside state that sends no event; zero means none.
	// It is never shorter than MinDrift (W3).
	Drift time.Duration
	// After are the steps that must run when this one Changed.
	After []string
	// When, if set, says whether the step applies now (a leader-only step:
	// am I the leader). While it reports false the step does not run, its
	// reasons are dropped, and it starts no MinGap hold, so the first reason
	// after it turns true runs the step at once. Its own source (a Leader
	// wake) must announce that turn.
	When func() bool
	Run  func(ctx context.Context) (Result, error)
}

const (
	// MinDrift is the shortest drift (W3).
	MinDrift = 15 * time.Second
	// MinGap is the shortest time between two runs of one step (W4).
	MinGap = 250 * time.Millisecond
	// DefaultSafety is the first safety pass period (W7).
	DefaultSafety = 5 * time.Minute
	backoffFirst  = time.Second
	backoffMax    = 30 * time.Second
	missedKeep    = 32
)

// Missed is one change a safety pass made that no reason had asked for
// (W7): a source the step forgot to name.
type Missed struct {
	Step string    `json:"step"`
	At   time.Time `json:"at"`
}

// StepStatus is one step as diagnostics show it (W8).
type StepStatus struct {
	Name     string    `json:"name"`
	LastRun  time.Time `json:"lastRun,omitzero"`
	Why      []string  `json:"why,omitempty"`
	Took     string    `json:"took,omitempty"`
	Runs     uint64    `json:"runs"`
	Next     time.Time `json:"next,omitzero"`
	Error    string    `json:"error,omitempty"`
	Failures int       `json:"failures,omitempty"`
	Skipped  uint64    `json:"skipped,omitempty"`
}

// Loop runs its steps in order, each only when it has a reason (W1–W7).
// One goroutine runs it; a step never runs concurrently with another.
type Loop struct {
	Name  string
	Hub   *Hub
	Steps []Step
	// Safety is the safety pass period; zero means DefaultSafety.
	Safety time.Duration
	// Problem is told each step's error (nil when it clears): the R18
	// problems table (diagnostics C3).
	Problem func(step string, err error)
	// Now is the clock, for tests.
	Now func() time.Time
	// AfterPass, when set, runs after a pass in which some step ran.
	AfterPass func()

	mu     sync.Mutex
	state  []stepState
	missed []Missed
}

type stepState struct {
	sub      *Sub
	dirty    map[string]struct{}
	lastRun  time.Time
	next     time.Time // the step's own deadline
	retry    time.Time // backoff after an error
	drift    time.Time
	failures int
	status   StepStatus
}

func (l *Loop) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Run runs the loop until ctx ends. The first pass runs every step.
func (l *Loop) Run(ctx context.Context) {
	wake := make(chan struct{}, 1)
	l.mu.Lock()
	l.state = make([]stepState, len(l.Steps))
	for i, s := range l.Steps {
		l.state[i] = stepState{sub: l.Hub.watch(l.Name+"/"+s.Name, wake, s.On), dirty: map[string]struct{}{"start": {}}, status: StepStatus{Name: s.Name}}
	}
	l.mu.Unlock()
	defer func() {
		for _, st := range l.state {
			st.sub.Close()
		}
	}()
	safety := l.Safety
	if safety <= 0 {
		safety = DefaultSafety
	}
	nextSafety := l.now().Add(safety)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		now := l.now()
		safe := !now.Before(nextSafety)
		if safe {
			nextSafety = now.Add(safety)
		}
		if l.pass(ctx, now, safe) && l.AfterPass != nil && ctx.Err() == nil {
			l.AfterPass()
		}
		if ctx.Err() != nil {
			return
		}
		at := l.earliest(nextSafety)
		timer.Reset(max(at.Sub(l.now()), 0))
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-timer.C:
		}
	}
}

// pass runs the steps that have a reason, in order. It reports whether
// any step ran.
// dirtyMax bounds the distinct reasons a step gathers between runs. Wake
// keys can name one app each (EN4), so a step held back by a retry on a
// cluster with many apps would otherwise collect one reason per app. Past
// the bound a keyed reason ("engine:app:t/a") is kept as its kind
// ("engine"), which a step reads as "anything of that kind".
const dirtyMax = 64

func (st *stepState) addReason(r string) {
	if _, ok := st.dirty[r]; !ok && len(st.dirty) >= dirtyMax {
		if kind, _, keyed := strings.Cut(r, ":"); keyed {
			r = kind
		}
	}
	st.dirty[r] = struct{}{}
}

func (l *Loop) pass(ctx context.Context, now time.Time, safe bool) (ran bool) {
	for i := range l.Steps {
		if ctx.Err() != nil {
			return ran
		}
		step := l.Steps[i]
		st := &l.state[i]
		fresh := st.sub.Reasons()
		for _, r := range fresh {
			st.addReason(r)
		}
		// A step backing off after an error retries at most backoffFirst
		// after its last run once one of its own sources fires: the event
		// it waits for (a peer opening the path) has likely just come, so
		// it does not sit out the rest of a 16s or 30s backoff (lab vps1
		// 2026-12-05: web 503 for 31s after the paths had opened). The
		// failure count stays, so a step that keeps failing with no event
		// still backs off fully, and an event storm runs it at most once a
		// second.
		if len(fresh) != 0 && !st.retry.IsZero() {
			if soon := st.lastRun.Add(backoffFirst); soon.Before(st.retry) {
				st.retry = soon
			}
		}
		due := func(t time.Time) bool { return !t.IsZero() && !now.Before(t) }
		if due(st.next) {
			st.dirty["deadline"] = struct{}{}
		}
		if due(st.drift) {
			st.dirty["drift"] = struct{}{}
		}
		if due(st.retry) {
			st.dirty["retry"] = struct{}{}
		}
		if safe && len(st.dirty) == 0 {
			st.dirty["safety"] = struct{}{}
		}
		if len(st.dirty) == 0 {
			continue
		}
		if step.When != nil && !step.When() {
			clear(st.dirty)
			continue
		}
		if !st.retry.IsZero() && now.Before(st.retry) {
			continue // backing off (W5); the reasons stay
		}
		if !st.lastRun.IsZero() && now.Sub(st.lastRun) < MinGap {
			continue // too soon (W4); earliest() wakes at lastRun+MinGap
		}
		// Held back by MinGap or a retry, a safety reason waits in dirty;
		// a run with no other reason is still a safety-only run.
		_, onlySafety := st.dirty["safety"]
		onlySafety = onlySafety && len(st.dirty) == 1
		why := make([]string, 0, len(st.dirty))
		for r := range st.dirty {
			why = append(why, r)
		}
		clear(st.dirty)
		sort.Strings(why)
		ran = true
		start := l.now()
		res, err := step.Run(context.WithValue(ctx, whyKey{}, slices.Clone(why)))
		took := l.now().Sub(start)
		l.mu.Lock()
		st.lastRun, st.next = start, res.Next
		if err == nil && res.Skipped {
			st.status.Skipped++
		} else {
			st.status.LastRun, st.status.Why, st.status.Took = start, why, took.Round(time.Millisecond).String()
			st.status.Runs++
		}
		st.status.Next = res.Next
		if step.Drift > 0 {
			st.drift = start.Add(max(step.Drift, MinDrift))
		}
		if err != nil {
			st.failures++
			st.retry = start.Add(backoff(st.failures))
			st.status.Error, st.status.Failures = err.Error(), st.failures
		}
		// A skip did no work, so it neither clears nor counts a failure.
		cleared := err == nil && !res.Skipped && st.failures > 0
		if err == nil && !res.Skipped {
			st.failures, st.retry = 0, time.Time{}
			st.status.Error, st.status.Failures = "", 0
		}
		if err == nil && res.Changed && onlySafety {
			l.missed = append(l.missed, Missed{Step: step.Name, At: start})
			if len(l.missed) > missedKeep {
				l.missed = l.missed[len(l.missed)-missedKeep:]
			}
		}
		l.mu.Unlock()
		if l.Problem != nil && (err != nil || cleared) {
			l.Problem(step.Name, err)
		}
		if err == nil && res.Changed {
			for _, after := range step.After {
				for j := range l.Steps {
					if l.Steps[j].Name == after {
						l.state[j].dirty["after:"+step.Name] = struct{}{}
					}
				}
			}
		}
	}
	return ran
}

// earliest is when the loop must look again with no wake: the earliest
// deadline, drift, retry or MinGap hold of any step, or the safety pass.
//
// A step that backs off (retry set) is looked at again at its retry, not
// earlier: its own deadline and drift, already past, only mark it dirty and
// pass() then skips it until the retry, so counting them made earliest()
// return a past time and the loop spin until the retry. A step whose When()
// is false is skipped by pass() with no run to advance its times, so a past
// time of it is not a reason to wake either.
func (l *Loop) earliest(safety time.Time) time.Time {
	at := safety
	now := l.now()
	take := func(t time.Time) {
		if !t.IsZero() && t.Before(at) {
			at = t
		}
	}
	for i := range l.state {
		st := &l.state[i]
		if when := l.Steps[i].When; when != nil && !when() {
			for _, t := range []time.Time{st.next, st.drift, st.retry} {
				if t.After(now) {
					take(t)
				}
			}
			continue
		}
		if !st.retry.IsZero() {
			// Held by the backoff and by MinGap; next and drift wait.
			take(laterOf(st.retry, st.lastRun.Add(MinGap)))
			continue
		}
		take(st.next)
		take(st.drift)
		// One that is held by MinGap waits for the gap to end.
		if len(st.dirty) != 0 || st.sub.pending() {
			take(st.lastRun.Add(MinGap))
		}
	}
	return at
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// backoff is the wait after the n-th error in a row (W5): 1, 2, 4, 8 … 30s,
// ±10%.
func backoff(n int) time.Duration {
	d := backoffFirst
	for i := 1; i < n && d < backoffMax; i++ {
		d *= 2
	}
	d = min(d, backoffMax)
	jitter := time.Duration(rand.Int64N(int64(d)/5+1)) - d/10
	return d + jitter
}

// Status is each step's last run, for diagnostics (W8).
func (l *Loop) Status() ([]StepStatus, []Missed) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]StepStatus, len(l.state))
	for i, st := range l.state {
		out[i] = st.status
	}
	return out, append([]Missed(nil), l.missed...)
}
