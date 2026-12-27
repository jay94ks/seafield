// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"sync/atomic"
	"time"
)

// Reading marks the sfcd calls made for one read request. The adapter
// counts them, runs them on the login's read connections, and starts no
// further one once nobody waits for the result. A call already on the wire
// always finishes.
type Reading struct {
	stop  func() bool
	gone  <-chan struct{}
	calls atomic.Int64
	// waitUntil: no call of this read waits for a connection past it.
	waitUntil time.Time
	waitedOut atomic.Bool
}

// readWait is under the 10 s an ingress gives an answer to start in, so a
// read that finds no free connection says so itself.
const readWait = 9 * time.Second

// NewReading returns a Reading that starts now. stop reports that nobody
// waits for the result, and gone is closed when that happens, so a call
// waiting for a connection leaves; both may be nil.
func NewReading(stop func() bool, gone <-chan struct{}) *Reading {
	return &Reading{stop: stop, gone: gone, waitUntil: time.Now().Add(readWait)}
}

// Calls is how many calls were started.
func (r *Reading) Calls() int { return int(r.calls.Load()) }

// WaitedOut reports that a call found no free connection in time.
func (r *Reading) WaitedOut() bool { return r.waitedOut.Load() }

func (r *Reading) start() bool {
	if r.stop != nil && r.stop() {
		return false
	}
	r.calls.Add(1)
	return true
}

type readingKey struct{}

// WithReading marks ctx's sfcd calls as r's.
func WithReading(ctx context.Context, r *Reading) context.Context {
	return context.WithValue(ctx, readingKey{}, r)
}

func readingOf(ctx context.Context) *Reading {
	r, _ := ctx.Value(readingKey{}).(*Reading)
	return r
}

const unwanted = "nobody waits for this read any more"
