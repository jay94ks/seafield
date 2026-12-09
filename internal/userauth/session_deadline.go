// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"sync"
	"time"
)

// sessionContext is a context that ends when its session does, like
// context.WithDeadline, except that a renewed session moves the deadline
// later (Extend). It ends with context.DeadlineExceeded at the deadline and
// with its parent's error when the parent ends first.
type sessionContext struct {
	parent context.Context
	done   chan struct{}
	stop   func() bool

	mu    sync.Mutex
	err   error
	until time.Time
	timer *time.Timer
}

func withSessionDeadline(parent context.Context, until time.Time) (*sessionContext, context.CancelFunc) {
	c := &sessionContext{parent: parent, done: make(chan struct{}), until: until}
	// Both callbacks wait for the lock, so neither runs half set up.
	c.mu.Lock()
	c.timer = time.AfterFunc(time.Until(until), func() { c.finish(context.DeadlineExceeded) })
	c.stop = context.AfterFunc(parent, func() { c.finish(parent.Err()) })
	c.mu.Unlock()
	return c, func() { c.finish(context.Canceled) }
}

func (c *sessionContext) finish(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	if err == nil {
		err = context.Canceled
	}
	c.err = err
	c.timer.Stop()
	c.stop()
	close(c.done)
}

// Extend moves the deadline to until when that is later and the context
// has not ended yet; it reports whether the context still runs.
func (c *sessionContext) Extend(until time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return false
	}
	if until.After(c.until) {
		if !c.timer.Stop() {
			return false // the deadline is passing now
		}
		c.until = until
		c.timer.Reset(time.Until(until))
	}
	return true
}

func (c *sessionContext) Deadline() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.until, true
}

func (c *sessionContext) Done() <-chan struct{} { return c.done }

func (c *sessionContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *sessionContext) Value(key any) any { return c.parent.Value(key) }
