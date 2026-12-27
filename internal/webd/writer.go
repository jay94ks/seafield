// SPDX-License-Identifier: Apache-2.0

package webd

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// WriterRenewEvery is how often sfwd renews its hold, and WriterValid how
	// long after sending an accepted ask it may go on acting. The leader keeps
	// a lost writer's hold longer than this.
	WriterRenewEvery = 5 * time.Second
	WriterValid      = 20 * time.Second
	// holdCheck is how often Hold looks.
	holdCheck = 500 * time.Millisecond
)

// Writer is sfwd's side of the writer hold.
type Writer struct {
	Socket string
	Logf   func(string, ...any)
	// Clock counts time asleep too; it defaults to CLOCK_BOOTTIME.
	Clock func() time.Duration
	// Every is the pause between asks; tests shorten it.
	Every time.Duration

	mu        sync.Mutex
	off       bool
	offUntil  time.Duration
	term, seq uint64
	until     time.Duration
	node      string
	reason    string
}

func boottime() time.Duration {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		// Never expected on Linux. A huge time stops the writer.
		return 1<<62 - 1
	}
	return time.Duration(ts.Nano())
}

func (w *Writer) clock() time.Duration {
	if w.Clock != nil {
		return w.Clock()
	}
	return boottime()
}

// Allowed reports whether sfwd may write and act now, under which number
// (zero when there is no writer rule), and when not, the server that has the
// writer (if another) and the reason.
func (w *Writer) Allowed() (ok bool, term, seq uint64, node, reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case w.off && w.clock() < w.offUntil:
		return true, 0, 0, "", ""
	case w.seq != 0 && w.clock() < w.until:
		return true, w.term, w.seq, "", ""
	}
	return false, 0, 0, w.node, w.reason
}

// Run keeps the hold until ctx ends. Call it once the web data is open. It
// does not release at the end: the web data stays on this server, so the hold
// must not move to another one while sfwd restarts.
func (w *Writer) Run(ctx context.Context) {
	every := w.Every
	if every == 0 {
		every = WriterRenewEvery
	}
	last := ""
	for ctx.Err() == nil {
		w.step(ctx)
		ok, term, _, node, reason := w.Allowed()
		state := "writer"
		switch {
		case ok && term == 0:
			state = "no writer rule"
		case !ok:
			state = "not the writer: " + reason + " " + node
		}
		if state != last && w.Logf != nil {
			w.Logf("web daemon: %s", state)
			last = state
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
}

func (w *Writer) step(ctx context.Context) {
	w.mu.Lock()
	rq := Request{Version: Version, Op: OpWriter, Do: WriterTake}
	if w.seq != 0 {
		rq.Do, rq.Term, rq.Seq = WriterRenew, w.term, w.seq
	}
	w.mu.Unlock()
	sent := w.clock()
	a, err := askWriter(ctx, w.Socket, rq)
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case unknownOp(err):
		// A sfcd of before the rule does not know the ask.
		w.off, w.offUntil = true, sent+WriterValid
	case err != nil:
		// Without the rule sfwd goes on for as long as the last answer
		// that said so holds, so that a restart of sfcd stops nothing.
		w.node, w.reason = "", "sfcd does not answer"
	case a.Off:
		w.off, w.offUntil, w.term, w.seq = true, sent+WriterValid, 0, 0
	case a.Reason == "" && a.Seq != 0:
		w.off, w.term, w.seq, w.until = false, a.Term, a.Seq, sent+WriterValid
		w.node, w.reason = "", ""
	default:
		w.off = false
		w.node, w.reason = a.Node, a.Reason
		if a.Reason == "not-holder" {
			w.term, w.seq = 0, 0
		}
	}
}

// Hold gives a context that ends when sfwd may no longer act, so that a call
// still out when the hold runs down is cut off. ok is false when it may not
// act now.
func (w *Writer) Hold(parent context.Context) (ctx context.Context, cancel context.CancelFunc, ok bool) {
	ctx, cancel = context.WithCancel(parent)
	if allowed, _, _, _, _ := w.Allowed(); !allowed {
		cancel()
		return ctx, cancel, false
	}
	go func() {
		t := time.NewTicker(holdCheck)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if allowed, _, _, _, _ := w.Allowed(); !allowed {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel, true
}
