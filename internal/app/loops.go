// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"runtime/pprof"
	"time"
)

// loopStart says whether a goLoop runs its body once before the first wait.
type loopStart bool

const (
	loopAfterTick loopStart = false
	loopRunFirst  loopStart = true
)

// goLoop starts one named background loop on r.wg (R18 2.5): body runs
// every `every`, and also when wake fires if wake is not nil, until r.ctx
// ends. The goroutine carries the pprof label loop=name, so a goroutine
// dump (SIGQUIT) names it. Steps driven by events belong on a wait.Loop
// instead; goLoop is for the loops that still poll on a fixed period.
// body keeps its own logging and error fields: goLoop changes only how the
// loop is started and stopped.
func (r *Runtime) goLoop(name string, every time.Duration, wake <-chan struct{}, start loopStart, body func()) {
	if r.holdsOff("loop:" + name) {
		return
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		pprof.Do(context.Background(), pprof.Labels("loop", name), func(context.Context) {
			runLoop(r.ctx, every, wake, start, body)
		})
	}()
}

// runLoop is goLoop's loop, apart for tests.
func runLoop(ctx context.Context, every time.Duration, wake <-chan struct{}, start loopStart, body func()) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	if start == loopRunFirst {
		body()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-wake:
		}
		body()
	}
}
