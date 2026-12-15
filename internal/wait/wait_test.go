// SPDX-License-Identifier: Apache-2.0

package wait

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNotifyMatchesKeysAndCoalesces(t *testing.T) {
	h := NewHub()
	apps := h.Watch("apps", On(Books, "control/apps"))
	any := h.Watch("any", On(Engine))
	defer apps.Close()
	defer any.Close()
	h.Notify(Books, "control/catalog")
	select {
	case <-apps.C:
		t.Fatal("woke on a book it does not read")
	default:
	}
	// Many wakes leave one signal and every reason (W4).
	for range 100 {
		h.Notify(Books, "control/apps")
	}
	h.Notify(Engine, "container")
	<-apps.C
	select {
	case <-apps.C:
		t.Fatal("wakes did not coalesce")
	default:
	}
	if r := apps.Reasons(); !slices.Equal(r, []string{"books:control/apps"}) {
		t.Fatal(r)
	}
	<-any.C
	if r := any.Reasons(); !slices.Equal(r, []string{"engine:container"}) {
		t.Fatal(r)
	}
	// A wake with no key is a rebuild: it reaches every key (W6).
	h.Notify(Books)
	<-apps.C
	if r := apps.Reasons(); !slices.Equal(r, []string{"books"}) {
		t.Fatal(r)
	}
	if s := h.Status(); len(s) != 2 || s[0].Name != "any" || s[1].Wakes != 101 {
		t.Fatalf("%+v", s)
	}
}

func TestUntilWaitsForWakesNotPolls(t *testing.T) {
	h := NewHub()
	var v atomic.Int64
	checks := atomic.Int64{}
	done := make(chan error, 1)
	go func() {
		done <- Until(context.Background(), h, "leader", 10*time.Second, []Source{On(Leader)}, func() (bool, error) {
			checks.Add(1)
			return v.Load() == 2, nil
		})
	}()
	for checks.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	v.Store(1)
	h.Notify(Leader)
	v.Store(2)
	h.Notify(Leader)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := checks.Load(); n < 2 || n > 3 {
		t.Fatal("checked", n, "times")
	}
	// The limit answers with what was awaited (W14).
	err := Until(context.Background(), h, "join", 20*time.Millisecond, []Source{On(Books, "control/members")}, func() (bool, error) { return false, nil })
	var le *LimitError
	if !errors.As(err, &le) || le.Name != "join" || le.On[0].Keys[0] != "control/members" {
		t.Fatal(err)
	}
}

func TestFollowBooksWakesOnlyMovedBooks(t *testing.T) {
	h := NewHub()
	apps := h.Watch("apps", On(Books, "control/apps"))
	cat := h.Watch("cat", On(Books, "control/catalog"))
	var mu sync.Mutex
	roots := map[string]uint64{"control/apps": 1, "control/catalog": 1}
	changes := make(chan struct{})
	read := make(chan struct{}, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.FollowBooks(ctx, func() <-chan struct{} { return changes }, func(keys []string) (map[string]any, bool) {
		mu.Lock()
		defer mu.Unlock()
		out := map[string]any{}
		for _, k := range keys {
			out[k] = roots[k]
		}
		read <- struct{}{}
		return out, true
	})
	<-read // the first view is the base, it wakes nobody
	mu.Lock()
	roots["control/apps"] = 2
	mu.Unlock()
	changes <- struct{}{}
	<-apps.C
	changes <- struct{}{} // nothing moved
	select {
	case <-cat.C:
		t.Fatal("catalog did not move")
	case <-time.After(20 * time.Millisecond):
	}
}

func TestLoopRunsOnlyStepsWithAReason(t *testing.T) {
	h := NewHub()
	var mu sync.Mutex
	var runs []string
	record := func(name string, res Result, err error) func(context.Context) (Result, error) {
		return func(context.Context) (Result, error) {
			mu.Lock()
			runs = append(runs, name)
			mu.Unlock()
			return res, err
		}
	}
	l := &Loop{Name: "modules", Hub: h, Safety: time.Hour, Steps: []Step{
		{Name: "certs", On: []Source{On(Books, "control/certificates")}, After: []string{"blocks"}, Run: record("certs", Result{Changed: true}, nil)},
		{Name: "blocks", On: []Source{On(Books, "control/ingress")}, Run: record("blocks", Result{}, nil)},
		{Name: "apps", On: []Source{On(Books, "control/apps")}, Run: record("apps", Result{}, nil)},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	waitRuns := func(n int) []string {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			if len(runs) >= n {
				out := slices.Clone(runs)
				runs = nil
				mu.Unlock()
				return out
			}
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("runs did not come")
		return nil
	}
	// The first pass runs every step.
	if r := waitRuns(3); !slices.Equal(r, []string{"certs", "blocks", "apps"}) {
		t.Fatal(r)
	}
	time.Sleep(MinGap)
	// A change to the apps book runs apps only.
	h.Notify(Books, "control/apps")
	if r := waitRuns(1); !slices.Equal(r, []string{"apps"}) {
		t.Fatal(r)
	}
	time.Sleep(MinGap)
	// A certificate change runs certs, then blocks after it (After).
	h.Notify(Books, "control/certificates")
	if r := waitRuns(2); !slices.Equal(r, []string{"certs", "blocks"}) {
		t.Fatal(r)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	idle := len(runs)
	mu.Unlock()
	if idle != 0 {
		t.Fatal("ran with no reason")
	}
}

func TestLoopBacksOffAFailingStepAndRecordsMissedReasons(t *testing.T) {
	h := NewHub()
	var fails atomic.Int64
	var problems []error
	var pmu sync.Mutex
	l := &Loop{Name: "x", Hub: h, Safety: 40 * time.Millisecond,
		Problem: func(step string, err error) { pmu.Lock(); problems = append(problems, err); pmu.Unlock() },
		Steps: []Step{
			{Name: "bad", Run: func(context.Context) (Result, error) { fails.Add(1); return Result{}, errors.New("boom") }},
			{Name: "quiet", Run: func(context.Context) (Result, error) { return Result{Changed: true}, nil }},
		}}
	ctx, cancel := context.WithCancel(context.Background())
	go l.Run(ctx)
	time.Sleep(300 * time.Millisecond)
	cancel()
	// One failure, then the 1s backoff holds it: the safety passes do not
	// rerun it (W5).
	if n := fails.Load(); n != 1 {
		t.Fatal("failing step ran", n, "times")
	}
	status, missed := l.Status()
	if status[0].Failures != 1 || status[0].Error != "boom" {
		t.Fatalf("%+v", status[0])
	}
	// "quiet" changed something on a safety pass no reason asked for.
	if len(missed) == 0 || missed[0].Step != "quiet" {
		t.Fatalf("%+v", missed)
	}
	pmu.Lock()
	defer pmu.Unlock()
	if len(problems) != 1 || problems[0] == nil {
		t.Fatal(problems)
	}
}

func TestBackoff(t *testing.T) {
	for n, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 3: 4 * time.Second, 4: 8 * time.Second, 6: 30 * time.Second, 20: 30 * time.Second} {
		for range 20 {
			if d := backoff(n); d < want*9/10 || d > want*11/10 {
				t.Fatal(n, d)
			}
		}
	}
}

func TestRecordKeepsRunOrderAndFailures(t *testing.T) {
	var r Record
	now := time.Now()
	r.Ran("certs", []string{"books:control/certificates"}, now, time.Millisecond, nil)
	r.Ran("apps", []string{"tick"}, now, 2*time.Millisecond, errors.New("boom"))
	r.Ran("apps", []string{"tick"}, now, 2*time.Millisecond, errors.New("boom"))
	r.Ran("certs", []string{"tick"}, now, time.Millisecond, nil)
	s, missed := r.Status()
	if len(s) != 2 || s[0].Name != "certs" || s[0].Runs != 2 || s[1].Failures != 2 || s[1].Error != "boom" || missed != nil {
		t.Fatalf("%+v", s)
	}
	r.Ran("apps", nil, now, 0, nil)
	if s, _ := r.Status(); s[1].Failures != 0 || s[1].Error != "" {
		t.Fatalf("%+v", s[1])
	}
}

func TestLoopAfterPassOnlyWhenAStepRan(t *testing.T) {
	h := NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runs := make(chan struct{}, 8)
	passes := make(chan struct{}, 8)
	l := &Loop{Name: "t", Hub: h, Steps: []Step{{Name: "a", On: []Source{On(Wake, "a")}, Run: func(context.Context) (Result, error) {
		runs <- struct{}{}
		return Result{}, nil
	}}}, AfterPass: func() { passes <- struct{}{} }}
	go l.Run(ctx)
	<-runs
	<-passes
	select {
	case <-passes:
		t.Fatal("a pass with no step run called AfterPass")
	case <-time.After(300 * time.Millisecond):
	}
	h.Notify(Wake, "a")
	<-runs
	<-passes
}

// A step whose When is false neither runs nor starts a MinGap hold: the
// first reason after When turns true runs it at once (a candidate's pass
// must not delay the new leader's).
func TestLoopWhenFalseStartsNoHold(t *testing.T) {
	h := NewHub()
	var leader atomic.Bool
	runs := make(chan time.Time, 8)
	l := &Loop{Name: "members", Hub: h, Safety: time.Hour, Steps: []Step{
		{Name: "leader", On: []Source{On(Leader)}, When: leader.Load, Run: func(context.Context) (Result, error) {
			runs <- time.Now()
			return Result{}, nil
		}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	h.Notify(Leader)
	select {
	case <-runs:
		t.Fatal("ran while When was false")
	case <-time.After(50 * time.Millisecond):
	}
	leader.Store(true)
	sent := time.Now()
	h.Notify(Leader)
	select {
	case at := <-runs:
		if at.Sub(sent) >= MinGap/2 {
			t.Fatal("held back after When turned true", at.Sub(sent))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not run once When turned true")
	}
}

// A step sees why it runs; a skipped run counts apart from real runs.
func TestLoopWhyAndSkipped(t *testing.T) {
	h := NewHub()
	whys := make(chan []string, 8)
	l := &Loop{Name: "w", Hub: h, Safety: time.Hour, Steps: []Step{
		{Name: "s", On: []Source{On(Engine)}, Run: func(ctx context.Context) (Result, error) {
			whys <- Why(ctx)
			return Result{Skipped: OnlyDrift(ctx) || slices.Contains(Why(ctx), "engine")}, nil
		}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	if why := <-whys; !slices.Equal(why, []string{"start"}) {
		t.Fatal(why)
	}
	time.Sleep(MinGap)
	h.Notify(Engine)
	if why := <-whys; !slices.Equal(why, []string{"engine"}) {
		t.Fatal(why)
	}
	// The run's result is recorded just after it returns.
	deadline := time.Now().Add(5 * time.Second)
	for {
		steps, _ := l.Status()
		if steps[0].Runs == 1 && steps[0].Skipped == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("runs %d skipped %d", steps[0].Runs, steps[0].Skipped)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if OnlyDrift(context.Background()) || Why(context.Background()) != nil {
		t.Fatal("why outside a step")
	}
}

// A skipped run did no work: it neither clears a failure nor counts one.
func TestLoopSkipKeepsFailure(t *testing.T) {
	h := NewHub()
	runs := make(chan struct{}, 8)
	var problems []error
	var mu sync.Mutex
	n := 0
	l := &Loop{Name: "w", Hub: h, Safety: time.Hour, Problem: func(_ string, err error) {
		mu.Lock()
		problems = append(problems, err)
		mu.Unlock()
	}, Steps: []Step{
		{Name: "s", On: []Source{On(Engine)}, Run: func(ctx context.Context) (Result, error) {
			n++
			defer func() { runs <- struct{}{} }()
			if n == 1 {
				return Result{}, errors.New("boom")
			}
			return Result{Skipped: true}, nil
		}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	<-runs
	time.Sleep(MinGap)
	h.Notify(Engine)
	<-runs
	deadline := time.Now().Add(5 * time.Second)
	for {
		steps, _ := l.Status()
		if steps[0].Skipped == 1 {
			if steps[0].Failures != 1 || steps[0].Error != "boom" {
				t.Fatalf("skip cleared the failure: %+v", steps[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no skip recorded: %+v", steps[0])
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(problems) != 1 || problems[0] == nil {
		t.Fatal("a skip reported the problem cleared", problems)
	}
}

// Per-app wake keys stay bounded while a step waits: past dirtyMax a keyed
// reason folds into its kind.
func TestStepReasonsBounded(t *testing.T) {
	st := &stepState{dirty: map[string]struct{}{}}
	for i := range 1000 {
		st.addReason(fmt.Sprintf("engine:app:t/a%d", i))
	}
	st.addReason("drift")
	if len(st.dirty) > dirtyMax+2 {
		t.Fatalf("%d reasons kept", len(st.dirty))
	}
	if _, ok := st.dirty["engine"]; !ok {
		t.Fatal("overflow not kept as its kind")
	}
	if _, ok := st.dirty["drift"]; !ok {
		t.Fatal("an unkeyed reason was lost")
	}
}

// A step backing off retries one second after its last run once its own
// source fires, not at the end of a long backoff (lab vps1 2026-12-05).
func TestEventCutsBackoff(t *testing.T) {
	h := NewHub()
	runs := 0
	cur := time.Unix(1000, 0)
	l := &Loop{Name: "t", Hub: h, Now: func() time.Time { return cur }, Steps: []Step{{Name: "s", On: []Source{On(Contact)}, Run: func(context.Context) (Result, error) {
		runs++
		return Result{}, errors.New("path not open yet")
	}}}}
	wake := make(chan struct{}, 1)
	l.state = []stepState{{sub: h.watch("t/s", wake, l.Steps[0].On), dirty: map[string]struct{}{}, failures: 4, lastRun: cur, retry: cur.Add(16 * time.Second)}}
	defer l.state[0].sub.Close()
	ctx := context.Background()
	if l.pass(ctx, cur.Add(time.Second), false) || runs != 0 {
		t.Fatal("ran with no reason")
	}
	h.Notify(Contact, "peer")
	if l.pass(ctx, cur.Add(500*time.Millisecond), false) || runs != 0 {
		t.Fatal("ran sooner than one second after the last run")
	}
	if at := l.earliest(cur.Add(time.Hour)); !at.Equal(cur.Add(time.Second)) {
		t.Fatal("next look at", at.Sub(cur))
	}
	if !l.pass(ctx, cur.Add(time.Second), false) || runs != 1 {
		t.Fatal("event did not cut the backoff", runs)
	}
	// The failure count stays: with no event the next retry backs off longer.
	if st := l.state[0]; st.failures != 5 || st.retry.Sub(cur) < 14*time.Second {
		t.Fatalf("failures %d retry %s", st.failures, st.retry.Sub(cur))
	}
}

// A failing step backing off, whose own deadline and drift are already past,
// is not looked at before its retry: earliest used to return the past time
// and the loop spun until the retry (managed step on jay1/vps-1, 2026-12-15).
func TestEarliestIgnoresPastDeadlineWhileBackingOff(t *testing.T) {
	h := NewHub()
	cur := time.Unix(1000, 0)
	l := &Loop{Name: "t", Hub: h, Now: func() time.Time { return cur }, Steps: []Step{{Name: "s", Run: func(context.Context) (Result, error) { return Result{}, nil }}}}
	l.state = []stepState{{sub: h.watch("t/s", make(chan struct{}, 1), nil), dirty: map[string]struct{}{}, failures: 3, lastRun: cur.Add(-10 * time.Second), retry: cur.Add(20 * time.Second), next: cur.Add(-5 * time.Second), drift: cur.Add(-3 * time.Second)}}
	defer l.state[0].sub.Close()
	safety := cur.Add(time.Hour)
	if at := l.earliest(safety); !at.Equal(cur.Add(20 * time.Second)) {
		t.Fatalf("next look at %s, want the retry (20s)", at.Sub(cur))
	}
	// Due retry held by MinGap: wake at the end of the gap, not in the past.
	l.state[0].retry, l.state[0].lastRun = cur.Add(-time.Second), cur.Add(-100*time.Millisecond)
	if at := l.earliest(safety); !at.Equal(cur.Add(MinGap - 100*time.Millisecond)) {
		t.Fatalf("held by MinGap: next look at %s", at.Sub(cur))
	}
}

// A step whose When() is false is skipped with no run to advance its past
// deadline, drift or retry; those must not make the loop spin.
func TestEarliestIgnoresPastTimesOfAStepWhoseWhenIsFalse(t *testing.T) {
	h := NewHub()
	cur := time.Unix(1000, 0)
	l := &Loop{Name: "t", Hub: h, Now: func() time.Time { return cur }, Steps: []Step{{Name: "s", When: func() bool { return false }, Run: func(context.Context) (Result, error) { return Result{}, nil }}}}
	l.state = []stepState{{sub: h.watch("t/s", make(chan struct{}, 1), nil), dirty: map[string]struct{}{}, lastRun: cur.Add(-10 * time.Second), next: cur.Add(-5 * time.Second), drift: cur.Add(-3 * time.Second), retry: cur.Add(-time.Second)}}
	defer l.state[0].sub.Close()
	safety := cur.Add(time.Hour)
	if at := l.earliest(safety); !at.Equal(safety) {
		t.Fatalf("spins: next look at %s", at.Sub(cur))
	}
	l.state[0].next = cur.Add(7 * time.Second)
	if at := l.earliest(safety); !at.Equal(cur.Add(7 * time.Second)) {
		t.Fatalf("a future deadline still counts: %s", at.Sub(cur))
	}
}
