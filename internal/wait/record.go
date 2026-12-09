// SPDX-License-Identifier: Apache-2.0

package wait

import (
	"slices"
	"sync"
	"time"
)

// Record keeps StepStatus for a loop that is not a Loop yet, so its steps
// show in diagnostics (W8) with why they ran and how long they took
// (module-event-loop.md E1). It changes nothing about when they run.
type Record struct {
	mu    sync.Mutex
	steps []StepStatus
}

// Ran records one run of step. A step seen for the first time is added at
// the end, so the order is the order the loop runs them.
func (r *Record) Ran(step string, why []string, start time.Time, took time.Duration, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.steps, func(s StepStatus) bool { return s.Name == step })
	if i < 0 {
		r.steps = append(r.steps, StepStatus{Name: step})
		i = len(r.steps) - 1
	}
	s := &r.steps[i]
	s.LastRun, s.Why, s.Took = start, slices.Clone(why), took.Round(time.Millisecond).String()
	s.Runs++
	if err != nil {
		s.Error, s.Failures = err.Error(), s.Failures+1
	} else {
		s.Error, s.Failures = "", 0
	}
}

// Status is each step's last run, in run order. A Record finds no missed
// reasons: it has no safety pass of its own.
func (r *Record) Status() ([]StepStatus, []Missed) {
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.steps), nil
}
