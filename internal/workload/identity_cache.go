// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/reconcile"
)

// identityCacheTTL bounds how long a proven (native ID, running) answer is
// reused. The engine's events drop an entry at once when its container
// changes; the bound only covers an event that is late or lost.
const identityCacheTTL = 5 * time.Second

// identityCache keeps the engine's answers of NetworkIdentity: which
// container is running for a task's applied generation. Only the engine part
// is cached. The task's own journal record is read again for every question
// and must be the same record the answer was proven against, so a changed
// generation, spec, stop or pending step is never answered from here. A
// refusal (not running, an error) is never kept.
type identityCache struct {
	mu     sync.Mutex
	live   bool   // the engine's event feed is connected
	epoch  uint64 // counts invalidations; a call that began before one stores nothing
	items  map[string]identityEntry
	flight map[string]*identityFlight
}

type identityEntry struct {
	record reconcile.Record
	native string
	at     time.Time
}

type identityFlight struct {
	record  reconcile.Record
	epoch   uint64 // the invalidation count when the check began
	done    chan struct{}
	native  string
	running bool
	err     error
}

// IdentityChanged drops the cached answers of the task key, or of every task
// for "": the engine reported a change of its container or networks.
func (m *Manager) IdentityChanged(key string) {
	c := &m.identities
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	if key == "" {
		clear(c.items)
		return
	}
	delete(c.items, key)
}

// SetIdentityEvents says whether the engine's event feed is connected. The
// cache answers only while it is: without the feed nothing would drop an entry
// whose container changed.
func (m *Manager) SetIdentityEvents(live bool) {
	c := &m.identities
	c.mu.Lock()
	defer c.mu.Unlock()
	c.live = live
	c.epoch++
	clear(c.items)
}

// flightCount is the number of checks in flight (tests).
func (m *Manager) flightCount() int {
	m.identities.mu.Lock()
	defer m.identities.mu.Unlock()
	return len(m.identities.flight)
}

// IdentityEventsLive says whether the cache is on (the event feed is connected).
func (m *Manager) IdentityEventsLive() bool {
	m.identities.mu.Lock()
	defer m.identities.mu.Unlock()
	return m.identities.live
}

// networkIdentity answers NetworkIdentity for the journal record before. One
// engine check serves the questions of that record that arrive while it runs.
func (m *Manager) networkIdentity(ctx context.Context, key string, before reconcile.Record, check func() (string, bool, error)) (string, bool, error) {
	c := &m.identities
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.items[key]; ok && c.live && now.Sub(e.at) < identityCacheTTL && sameProbeTask(e.record, before) {
		c.mu.Unlock()
		return e.native, true, nil
	}
	// A question joins a check only if nothing was invalidated since it began:
	// after an event the answer of an earlier check may be the old one.
	if f, ok := c.flight[key]; ok && f.epoch == c.epoch && sameProbeTask(f.record, before) {
		c.mu.Unlock()
		select {
		case <-f.done:
			if f.err != nil && ctx.Err() == nil && (errors.Is(f.err, context.Canceled) || errors.Is(f.err, context.DeadlineExceeded)) {
				// The asker that ran the check gave up; this one did not.
				return check()
			}
			return f.native, f.running, f.err
		case <-ctx.Done():
			return "", false, ctx.Err()
		}
	}
	epoch := c.epoch
	f := &identityFlight{record: before, epoch: epoch, done: make(chan struct{})}
	if c.flight == nil {
		c.flight = map[string]*identityFlight{}
	}
	// The newest check takes the place: questions after an invalidation join
	// it, not the one that began before. An earlier check still runs for its
	// own askers and leaves nothing behind when it ends.
	c.flight[key] = f
	c.mu.Unlock()

	f.native, f.running, f.err = check()

	c.mu.Lock()
	if c.flight[key] == f {
		delete(c.flight, key)
	}
	if f.err == nil && f.running && c.live && c.epoch == epoch {
		if c.items == nil {
			c.items = map[string]identityEntry{}
		}
		// The bound counts from when the check began, not from its end.
		c.items[key] = identityEntry{record: before, native: f.native, at: now}
		for k, e := range c.items {
			if time.Since(e.at) >= identityCacheTTL {
				delete(c.items, k)
			}
		}
	}
	c.mu.Unlock()
	close(f.done)
	return f.native, f.running, f.err
}
