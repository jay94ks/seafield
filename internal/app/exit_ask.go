// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"sync"
	"time"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// The answers about an ended container. Anything but the first three leaves
// it to the plain tries, and the reason says why.
const (
	exitReady = "ready"
	exitWait  = "wait"
	exitStop  = "stop"
	exitNone  = "none"

	exitNoPolicy      = "no-policy"
	exitError         = "error"
	exitTimeout       = "timeout"
	exitUnknownReason = "unknown-reason"
)

// exitAsked names one ended generation of a container.
type exitAsked struct {
	Key                  string
	Generation, Revision uint64
}

// exitService is a service an exit check could not reach although it may.
type exitService struct{ App, Service string }

// exitSeen is what a run's probes met: the service it may ask about and could
// not reach last, and why the last question it may not ask was refused.
type exitSeen struct {
	LastFailed exitService
	Denied     string
}

type exitAnswer struct {
	Answer   string
	Reason   string
	Seen     exitSeen
	Interval time.Duration
}

// exitCheckRun is one run of a container's exit check, ready to go.
type exitCheckRun struct {
	Timeout, Interval time.Duration
	Run               func(context.Context) (contract.Result, exitSeen, error)
}

type exitRunning struct {
	asked  exitAsked
	answer *exitAnswer
}

// exitAsker runs exit checks beside the pass over containers: at most one per
// container and limit on the node. The pass never waits; it takes the answer
// at a later one.
type exitAsker struct {
	limit int
	wake  func()

	mu      sync.Mutex
	running int
	byKey   map[string]*exitRunning
}

func newExitAsker(limit int, wake func()) *exitAsker {
	return &exitAsker{limit: limit, wake: wake, byKey: map[string]*exitRunning{}}
}

// ask returns the answer for asked, or false while there is none yet. check is
// nil for a service without an exit check.
func (a *exitAsker) ask(ctx context.Context, asked exitAsked, check *exitCheckRun) (exitAnswer, bool) {
	if check == nil {
		return exitAnswer{Answer: exitNone, Reason: exitNoPolicy}, true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.byKey[asked.Key]; r != nil {
		switch {
		case r.answer == nil:
			// One run at a time, also while it is for an older generation.
			return exitAnswer{}, false
		case r.asked == asked:
			delete(a.byKey, asked.Key)
			return *r.answer, true
		}
		delete(a.byKey, asked.Key)
	}
	if a.running >= a.limit {
		return exitAnswer{}, false
	}
	r := &exitRunning{asked: asked}
	a.byKey[asked.Key] = r
	a.running++
	go a.run(ctx, r, *check)
	return exitAnswer{}, false
}

func (a *exitAsker) run(ctx context.Context, r *exitRunning, check exitCheckRun) {
	ctx, cancel := context.WithTimeout(ctx, check.Timeout)
	defer cancel()
	result, seen, err := check.Run(ctx)
	answer := exitAnswer{Answer: exitNone, Seen: seen, Interval: check.Interval}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		answer.Reason = exitTimeout
	case err != nil:
		answer.Reason = exitError
	case result.Reason == exitReady || result.Reason == exitWait || result.Reason == exitStop:
		answer.Answer, answer.Reason = result.Reason, result.Reason
	default:
		answer.Reason = exitUnknownReason
	}
	a.mu.Lock()
	r.answer = &answer
	a.running--
	a.mu.Unlock()
	if a.wake != nil {
		a.wake()
	}
}
