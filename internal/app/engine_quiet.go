// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/wait"
)

// engineFeedMark is how far the engine event feed of one engine session has
// been applied, published only while every feature's view is current
// (engine.EventsConsumer.Current).
type engineFeedMark struct {
	session *sfcp.EngineSession
	boot    string
	last    uint64
}

// noteEngineFeed publishes the consumer's cursor for session, or clears it
// while a rescan is owed.
func (r *Runtime) noteEngineFeed(e *sfcp.EngineSession, c *engine.EventsConsumer) {
	if e == nil || c == nil || !c.Current() {
		r.engineFeed.Store(nil)
		return
	}
	cur := c.Cursor()
	r.engineFeed.Store(&engineFeedMark{session: e, boot: cur.Boot, last: cur.Last})
}

// engineHeadTimeout bounds one head request; a slow engine means "do the
// drift as before".
const engineHeadTimeout = 2 * time.Second

// engineQuiet asks the engine for its feed head (EN1, purpose 32 op "head")
// and reports whether sfcd has already applied every event up to it in the
// same engine boot, with every view current. Then a drift-only run of a step
// that follows engine events would only find what the events already told
// it. Any doubt (no session, an old sfed that answers invalid, an error, a
// new boot, events not applied yet) is false: do the drift.
func (r *Runtime) engineQuiet(ctx context.Context) bool {
	mark := r.engineFeed.Load()
	if mark == nil || mark.session == nil {
		return false
	}
	boot, last, ok := engineHead(ctx, mark.session)
	if !ok {
		return false
	}
	// Events that came while asking are applied by the lanes; compare with
	// the newest mark.
	now := r.engineFeed.Load()
	return now != nil && now.session == mark.session && now.boot == boot && boot != "" && now.last >= last
}

// engineHead asks the engine for its feed's boot and newest seq (purpose 32
// op "head"). ok is false on any doubt.
func engineHead(ctx context.Context, session *sfcp.EngineSession) (boot string, last uint64, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, engineHeadTimeout)
	defer cancel()
	st, err := session.Open(ctx)
	if err != nil {
		return "", 0, false
	}
	defer st.Close()
	stop := context.AfterFunc(ctx, func() { st.CancelRead(0); st.CancelWrite(0) })
	defer stop()
	req := engineRequest("head")
	body, err := json.Marshal(engine.EventsHead{Request: req})
	if err != nil {
		return "", 0, false
	}
	purpose := sfcp.Purpose(sfcp.EngineEvents)
	if err := st.WriteFrame(sfcp.Frame{Purpose: purpose, Kind: 1, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: body}}}); err != nil {
		return "", 0, false
	}
	answer, err := st.ReadFrame(sfcp.MaxBody)
	if err != nil || answer.Purpose != purpose || answer.Kind != 2 || len(answer.Fields) == 0 {
		return "", 0, false
	}
	head, err := schema.Decode[engine.EventsHeadAnswer](answer.Fields[0].Value)
	if err != nil || head.OpID != req.OpID || head.Result != engine.OpsApplied {
		return "", 0, false
	}
	return head.Boot, head.Last, true
}

// engineFeedStall is how long the feed may leave an event the engine has
// already stored undelivered before that is logged.
const engineFeedStall = time.Minute

// watchEngineFeed asks the engine for its feed head once a period and logs
// when the subscription has still not delivered what the engine held a
// full period earlier: then the engine is not pushing or sfcd is not
// reading, and no handler is to blame. It logs again when the feed catches
// up.
func (r *Runtime) watchEngineFeed(ctx context.Context, e *sfcp.EngineSession, received func() uint64) {
	t := time.NewTicker(engineFeedStall)
	defer t.Stop()
	var prevBoot string
	var prev uint64
	var since time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		boot, head, ok := engineHead(ctx, e)
		if !ok {
			continue
		}
		got := received()
		switch {
		case prevBoot == boot && got < prev:
			if since.IsZero() {
				since = time.Now().Add(-engineFeedStall)
				logsub.Warnf(logsub.Engine, "engine events: the feed has not delivered events the engine stored %s ago (received up to %d, engine had %d, now %d)", engineFeedStall, got, prev, head)
			}
		case !since.IsZero():
			logsub.Infof(logsub.Engine, "engine events: the feed caught up after about %s", time.Since(since).Round(time.Second))
			since = time.Time{}
		}
		prevBoot, prev = boot, head
	}
}

// skipEngineDrift reports whether a drift-only run of the modules step may
// be skipped: its one reason is the drift, its last run did not fail (a
// failing step's drift pass is its retry), and the engine feed head shows
// nothing missed.
func (r *Runtime) skipEngineDrift(ctx context.Context, step string) bool {
	return skipDrift(wait.OnlyDrift(ctx), r.problems.failing("modules", step), func() bool { return r.engineQuiet(ctx) })
}

// skipDrift asks the engine (quiet) only when nothing else rules the skip out.
func skipDrift(onlyDrift, failing bool, quiet func() bool) bool {
	return onlyDrift && !failing && quiet()
}
