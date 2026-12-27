// SPDX-License-Identifier: Apache-2.0

package engine

// This file (formerly package engineevents) is the one place sfcd (sfcd) takes the engine's
// numbered event feed (purpose 32, seafield/docs/sfcd-socket.md) and hands
// each event to the features that want it. The cursor is (engine boot, last
// seq); a new boot or a gap makes every feature rebuild its view from the
// engine's current state instead of trusting events it may have missed.
// Transport stays with the engine session. See
// devel/refactor/18-sfcd-structure.md 5.3.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/moby/moby/api/types/events"
)

// Subscribe is the purpose 32 "subscribe" request: push every event after After.
type EventsSubscribe struct {
	Request
	After uint64
}

// Subscribed is its answer: the engine's boot and its newest seq. Batches
// follow as kind 16.
type EventsSubscribed struct {
	Reply
	Boot string
	Last uint64
}

// Head is the purpose 32 "head" request (EN1, devel/design/event-wait.md 8):
// the engine's boot and newest seq without subscribing. A drift check that
// has seen Last of the same Boot knows no engine event came after.
type EventsHead struct {
	Request
}

// HeadAnswer is its answer.
type EventsHeadAnswer struct {
	Reply
	Boot string
	Last uint64
}

// Range is an inclusive run of seqs the engine dropped.
type EventsRange struct{ From, To uint64 }

// Batch is one pushed kind 16 body. Records wrap upstream events.Message, so
// it is read with plain encoding/json, not schema.Decode.
type EventsBatch struct {
	Boot    string
	Gap     *EventsRange
	Records []EventsRecord
}

// Record is one numbered engine event.
type EventsRecord struct {
	Seq   uint64         `json:"seq"`
	Boot  string         `json:"boot"`
	Event events.Message `json:"event"`
}

// Cursor is what the consumer keeps across restarts of sfcd.
type EventsCursor struct {
	Schema uint8
	Boot   string
	Last   uint64
}

// Handler is one feature's use of the feed. Handle must be idempotent: after
// a sfcd crash the events since the last saved cursor arrive again.
type EventsHandler struct {
	Name string
	// Lane groups handlers that must see each event in their listed order
	// (one marks what the next one's wake reads). Each lane runs on its own
	// goroutine with its own queue, so a slow or failing handler holds up
	// only its lane. "" is a lane of its own, named after the handler.
	Lane string
	// Wants picks the events Handle sees; nil takes every event.
	Wants func(events.Message) bool
	// Handle applies one event. A failure is tried again a few times for
	// this handler only, then logged, and the lane moves on; the feature's
	// own reconcile pass owns retrying after that.
	Handle func(ctx context.Context, r EventsRecord) error
	// Rescan rebuilds the feature's view from the engine's current state. It
	// runs on a new engine boot, a gap or a lane queue overflow, and again
	// until it succeeds. Nil means the feature keeps no view.
	Rescan func(ctx context.Context) error
}

// ErrResubscribe asks the session to subscribe again from Consumer.After:
// the engine's feed is behind the saved cursor (its event store was reset).
var ErrEventsResubscribe = errors.New("engineevents: engine feed behind cursor, subscribe again")

const (
	// eventsLaneQueue bounds the records one lane may hold. A lane that
	// falls this far behind drops its queue and rescans instead.
	eventsLaneQueue = 4096
	// eventsSlow is how long one handler call may run before it is logged.
	eventsSlow = 30 * time.Second
	// eventsRetries is how many more times a failed Handle is tried.
	eventsRetries  = 2
	eventsRetryMax = 30 * time.Second
)

// eventsLane is one goroutine's share of the handlers.
type eventsLane struct {
	name     string
	handlers []EventsHandler
	queue    []EventsRecord
	// done is the newest seq the lane finished while it was behind.
	done    uint64
	busy    bool
	running bool
	// overflowed is set while a dropped queue's loss is still unlogged.
	overflowed bool
}

// Consumer dispatches the feed. One engine session drives it at a time; the
// handlers run on one goroutine per lane.
type EventsConsumer struct {
	mu    sync.Mutex
	lanes []*eventsLane
	// cursor.Last is the newest seq handed to the lanes.
	cursor EventsCursor
	stale  map[string]bool
	// gaps counts the batches that said events were dropped.
	gaps uint64
	// gen changes when a new subscription replays the feed; a worker that
	// finishes a record of an older generation does not move its lane.
	gen uint64
	// ctx is the newest session's; workers start with it.
	ctx      context.Context
	progress func()

	saveMu sync.Mutex
	save   func(EventsCursor) error

	logf, warnf func(string, ...any)
	slow        time.Duration
	retryWait   time.Duration
	// still-failing log pacing per handler
	reportMu sync.Mutex
	failing  map[string]time.Time
}

// New refuses an empty or duplicate name or a nil Handle. save persists the
// cursor after each batch and whenever a lane catches up; cursor is the one
// saved last (zero at first start).
func NewEventsConsumer(handlers []EventsHandler, cursor EventsCursor, save func(EventsCursor) error) (*EventsConsumer, error) {
	seen := map[string]bool{}
	c := &EventsConsumer{save: save, stale: map[string]bool{}, failing: map[string]time.Time{}, ctx: context.Background(), slow: eventsSlow, retryWait: time.Second,
		logf:  func(format string, args ...any) { logsub.Infof(logsub.Engine, format, args...) },
		warnf: func(format string, args ...any) { logsub.Warnf(logsub.Engine, format, args...) }}
	lanes := map[string]*eventsLane{}
	for _, h := range handlers {
		if h.Name == "" || h.Handle == nil || seen[h.Name] {
			return nil, fmt.Errorf("engineevents: bad or duplicate handler %q", h.Name)
		}
		seen[h.Name] = true
		name := h.Lane
		if name == "" {
			name = h.Name
		}
		l := lanes[name]
		if l == nil {
			l = &eventsLane{name: name}
			lanes[name] = l
			c.lanes = append(c.lanes, l)
		}
		l.handlers = append(l.handlers, h)
	}
	if cursor.Schema == 0 {
		cursor.Schema = 1
	}
	c.cursor = cursor
	for _, l := range c.lanes {
		l.done = cursor.Last
	}
	return c, nil
}

// SetProgress sets a function called (on a lane's goroutine) whenever a lane
// catches up, so the caller can publish the newer cursor. Nil clears it.
func (c *EventsConsumer) SetProgress(f func()) {
	c.mu.Lock()
	c.progress = f
	c.mu.Unlock()
}

// Received is the newest seq the feed has delivered (handled or queued).
func (c *EventsConsumer) Received() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cursor.Last
}

// Gaps is how often the engine reported dropped events since this consumer
// was made.
func (c *EventsConsumer) Gaps() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gaps
}

// After is the value to subscribe from: the newest seq every lane finished.
func (c *EventsConsumer) After() uint64 { return c.Cursor().Last }

// Cursor returns the cursor every lane has applied: Last is the newest seq
// that no lane still has to handle.
func (c *EventsConsumer) Cursor() EventsCursor {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.appliedLocked()
}

func (c *EventsConsumer) appliedLocked() EventsCursor {
	out := c.cursor
	for _, l := range c.lanes {
		if c.behindLocked(l) && l.done < out.Last {
			out.Last = l.done
		}
	}
	return out
}

func (c *EventsConsumer) behindLocked(l *eventsLane) bool {
	if l.busy || len(l.queue) > 0 {
		return true
	}
	for _, h := range l.handlers {
		if c.stale[h.Name] {
			return true
		}
	}
	return false
}

// Current reports whether every feature's view is built from the feed: no
// rescan is still owed after a new boot or a gap, and no lane still holds
// events. Only then does the cursor say that nothing after it was missed
// (EN1).
func (c *EventsConsumer) Current() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.stale) > 0 {
		return false
	}
	for _, l := range c.lanes {
		if c.behindLocked(l) {
			return false
		}
	}
	return true
}

// Subscribed takes the subscribe answer. The feed is pushed again from
// After, so queued records are dropped. A different boot marks every view
// stale; a feed behind the cursor resets it and returns ErrResubscribe.
func (c *EventsConsumer) Subscribed(ctx context.Context, s EventsSubscribed) error {
	if s.Result != OpsApplied {
		return fmt.Errorf("engineevents: subscribe %s %s", s.Result, s.Reason)
	}
	c.mu.Lock()
	c.ctx = ctx
	c.gen++
	applied := c.appliedLocked()
	c.cursor.Last = applied.Last
	for _, l := range c.lanes {
		l.queue = nil
		l.done = applied.Last
	}
	if s.Boot != c.cursor.Boot {
		c.markStaleLocked(nil)
	}
	if s.Last < c.cursor.Last {
		c.cursor = EventsCursor{Schema: 1, Boot: s.Boot}
		for _, l := range c.lanes {
			l.done = 0
		}
		c.markStaleLocked(nil)
		cur := c.appliedLocked()
		c.mu.Unlock()
		return errors.Join(ErrEventsResubscribe, c.saveCursor(cur))
	}
	c.cursor.Boot = s.Boot
	c.startLocked()
	cur := c.appliedLocked()
	c.mu.Unlock()
	return c.saveCursor(cur)
}

// Apply hands one pushed batch to the lanes and saves the cursor. It never
// waits for a handler. Only a save failure is returned; handler failures
// are logged.
func (c *EventsConsumer) Apply(ctx context.Context, b EventsBatch) error {
	c.mu.Lock()
	c.ctx = ctx
	if b.Gap != nil {
		c.gaps++
	}
	if b.Boot != c.cursor.Boot || b.Gap != nil {
		c.markStaleLocked(nil)
		c.cursor.Boot = b.Boot
		if b.Gap != nil && b.Gap.To > c.cursor.Last {
			c.cursor.Last = b.Gap.To
		}
	}
	for _, r := range b.Records {
		if r.Seq <= c.cursor.Last {
			continue
		}
		for _, l := range c.lanes {
			if !laneWants(l, r.Event) {
				continue
			}
			if len(l.queue) >= eventsLaneQueue {
				// Too far behind: rebuild from the engine instead of
				// holding the rest of the feed.
				l.queue = nil
				l.overflowed = true
				c.markStaleLocked(l)
				continue
			}
			if !c.behindLocked(l) {
				l.done = c.cursor.Last
			}
			l.queue = append(l.queue, r)
		}
		c.cursor.Last = r.Seq
	}
	c.startLocked()
	cur := c.appliedLocked()
	c.mu.Unlock()
	return c.saveCursor(cur)
}

func laneWants(l *eventsLane, m events.Message) bool {
	for _, h := range l.handlers {
		if h.Wants == nil || h.Wants(m) {
			return true
		}
	}
	return false
}

// markStaleLocked marks the views of one lane, or of every lane when l is
// nil, to be rebuilt.
func (c *EventsConsumer) markStaleLocked(only *eventsLane) {
	for _, l := range c.lanes {
		if only != nil && l != only {
			continue
		}
		for _, h := range l.handlers {
			if h.Rescan != nil {
				c.stale[h.Name] = true
			}
		}
	}
}

// startLocked starts a worker for every lane with work and none running.
func (c *EventsConsumer) startLocked() {
	if c.ctx.Err() != nil {
		// The session ended; the next one starts the lanes again.
		return
	}
	for _, l := range c.lanes {
		if !l.running && c.behindLocked(l) {
			l.running = true
			go c.work(c.ctx, l)
		}
	}
}

func (c *EventsConsumer) saveCursor(cur EventsCursor) error {
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	return c.save(cur)
}

// work runs one lane until it has nothing left: owed rescans first, then the
// queued records in order.
func (c *EventsConsumer) work(ctx context.Context, l *eventsLane) {
	rescanWait := c.retryWait
	for {
		c.mu.Lock()
		if ctx.Err() != nil {
			l.running, l.busy = false, false
			// A newer session takes over the lane.
			c.startLocked()
			c.mu.Unlock()
			return
		}
		var rescan []EventsHandler
		for _, h := range l.handlers {
			if c.stale[h.Name] {
				rescan = append(rescan, h)
			}
		}
		if len(rescan) == 0 && len(l.queue) == 0 {
			l.busy = false
			if l.overflowed {
				l.overflowed = false
				c.warnf("engine events: lane %s fell %d events behind and was rebuilt from the engine", l.name, eventsLaneQueue)
			}
			cur, progress := c.appliedLocked(), c.progress
			c.mu.Unlock()
			if err := c.saveCursor(cur); err != nil {
				c.warnf("engine events: save cursor: %v", err)
			}
			if progress != nil {
				progress()
			}
			c.mu.Lock()
			if c.behindLocked(l) {
				// More came while saving.
				c.mu.Unlock()
				continue
			}
			l.running = false
			c.mu.Unlock()
			return
		}
		l.busy = true
		gen := c.gen
		var rec EventsRecord
		if len(rescan) == 0 {
			rec = l.queue[0]
			l.queue = l.queue[1:]
		}
		c.mu.Unlock()

		if len(rescan) > 0 {
			failed := false
			for _, h := range rescan {
				err := c.timed(h.Name, "rescan", 0, func() error { return h.Rescan(ctx) })
				c.report(h.Name, "rescan", err)
				c.mu.Lock()
				if err == nil && gen == c.gen {
					delete(c.stale, h.Name)
				}
				c.mu.Unlock()
				failed = failed || err != nil
			}
			if failed {
				if !sleepCtx(ctx, rescanWait) {
					continue
				}
				rescanWait = min(2*rescanWait, eventsRetryMax)
			} else {
				rescanWait = c.retryWait
			}
			continue
		}
		for _, h := range l.handlers {
			if h.Wants != nil && !h.Wants(rec.Event) {
				continue
			}
			var err error
			for attempt := 0; ; attempt++ {
				err = c.timed(h.Name, "handle", rec.Seq, func() error { return h.Handle(ctx, rec) })
				if err == nil || attempt >= eventsRetries || !sleepCtx(ctx, c.retryWait<<attempt) {
					break
				}
			}
			c.report(h.Name, "handle", err)
		}
		c.mu.Lock()
		if gen == c.gen && rec.Seq > l.done {
			l.done = rec.Seq
		}
		c.mu.Unlock()
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// timed runs one handler call and logs it when it runs longer than c.slow,
// and again when it ends, so a stuck feature is named in the log.
func (c *EventsConsumer) timed(name, step string, seq uint64, f func() error) error {
	start := time.Now()
	var fired atomic.Bool
	t := time.AfterFunc(c.slow, func() {
		fired.Store(true)
		c.warnf("engine events: %s %s still running after %s (seq %d); its lane waits, other handlers go on", name, step, c.slow, seq)
	})
	err := f()
	t.Stop()
	if fired.Load() {
		c.logf("engine events: %s %s finished after %s (seq %d)", name, step, time.Since(start).Round(time.Millisecond), seq)
	}
	return err
}

// report logs a handler failure when it starts and then at most every
// ten minutes while it keeps failing, and once when it clears.
func (c *EventsConsumer) report(name, step string, err error) {
	c.reportMu.Lock()
	defer c.reportMu.Unlock()
	key := name + "/" + step
	since, failing := c.failing[key]
	switch {
	case err == nil && failing:
		delete(c.failing, key)
		c.logf("engine events: %s %s recovered", name, step)
	case err != nil && !failing:
		c.failing[key] = time.Now()
		c.logf("engine events: %s %s failed: %v", name, step, err)
	case err != nil && time.Since(since) >= 10*time.Minute:
		c.failing[key] = time.Now()
		c.logf("engine events: %s %s still failing: %v", name, step, err)
	}
}
