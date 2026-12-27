// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Identical reads of one login that are in flight share one result, and a
// read nobody waits for any more starts no further sfcd call. The login,
// the path and the query make two reads identical; one that started before
// a write through this daemon or a change notice is never joined after it.

const (
	// A larger answer is a download: it goes straight to its own browser.
	flightBodyMax = 4 << 20
	// A read that takes longer is logged.
	slowRead = 3 * time.Second
)

type flightKey struct {
	login string
	uri   string
	// changes is how many writes and change notices came before.
	changes uint64
}

type flights struct {
	changes atomic.Uint64
	mu      sync.Mutex
	m       map[flightKey]*flight
}

// changed stops later reads from joining one already in flight.
func (f *flights) changed() { f.changes.Add(1) }

type flight struct {
	set *flights
	key flightKey
	// guarded by set.mu
	waiters []context.Context // the requests waiting for the result
	refused bool              // a call was refused: nobody may join
	own     bool              // not shared: a stream or a download
	gone    chan struct{}     // closed when refused
	landed  bool
	done    chan struct{}
	// set before done closes; nil: every waiter reads for itself
	answer *answer
}

type answer struct {
	status int
	header http.Header
	body   []byte
}

// stop reports that every request waiting for the flight is gone.
func (f *flight) stop() bool {
	f.set.mu.Lock()
	defer f.set.mu.Unlock()
	if f.own {
		return false // a stream ends with its own request
	}
	if f.refused {
		return true
	}
	for _, ctx := range f.waiters {
		if ctx.Err() == nil {
			return false
		}
	}
	f.refused = true
	close(f.gone)
	return true
}

func (f *flights) newFlight(key flightKey, ctx context.Context) *flight {
	return &flight{set: f, key: key, done: make(chan struct{}), gone: make(chan struct{}), waiters: []context.Context{ctx}}
}

// watch has a call that waits for a connection leave as soon as the last
// waiter does.
func (f *flight) watch(ctx context.Context) {
	context.AfterFunc(ctx, func() { f.stop() })
}

// join adds ctx to the flight of key, or starts one that ctx leads.
func (f *flights) join(key flightKey, ctx context.Context) (fl *flight, leader bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fl := f.m[key]; fl != nil && !fl.refused {
		fl.waiters = append(fl.waiters, ctx)
		return fl, false
	}
	fl = f.newFlight(key, ctx)
	if f.m == nil {
		f.m = map[flightKey]*flight{}
	}
	f.m[key] = fl
	return fl, true
}

// land hands a to the waiters. Only the first call counts.
func (f *flight) land(a *answer) {
	f.set.mu.Lock()
	defer f.set.mu.Unlock()
	if f.landed {
		return
	}
	f.landed, f.answer = true, a
	if a == nil {
		f.own = true
	}
	if f.set.m[f.key] == f {
		delete(f.set.m, f.key)
	}
	close(f.done)
}

// flightWriter keeps the leader's answer to hand to the others. An answer
// that is flushed, hijacked, attached as a file or large is not shared: it
// goes straight to the leader's browser and the others read for themselves.
type flightWriter struct {
	w      http.ResponseWriter
	f      *flight
	header http.Header
	status int
	body   bytes.Buffer
	direct bool
	// follow ties the handler to the leader's own request.
	follow func()
}

func (w *flightWriter) Header() http.Header {
	if w.direct {
		return w.w.Header()
	}
	return w.header
}

func (w *flightWriter) WriteHeader(code int) {
	if w.direct {
		w.w.WriteHeader(code)
		return
	}
	if w.status == 0 {
		w.status = code
		if w.header.Get("Content-Disposition") != "" {
			w.goDirect()
		}
	}
}

func (w *flightWriter) Write(b []byte) (int, error) {
	if !w.direct {
		w.WriteHeader(http.StatusOK) // keeps an earlier status
		if !w.direct && w.body.Len()+len(b) > flightBodyMax {
			w.goDirect()
		}
	}
	if w.direct {
		return w.w.Write(b)
	}
	return w.body.Write(b)
}

func (w *flightWriter) goDirect() {
	if w.direct {
		return
	}
	w.direct = true
	w.follow()
	w.f.land(nil)
	maps.Copy(w.w.Header(), w.header)
	if w.status != 0 {
		w.w.WriteHeader(w.status)
	}
	if w.body.Len() > 0 {
		_, _ = w.w.Write(w.body.Bytes())
		w.body = bytes.Buffer{}
	}
}

func (w *flightWriter) Flush() {
	w.goDirect()
	if f, ok := w.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *flightWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.w.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("connection cannot be hijacked")
	}
	w.direct = true
	w.follow()
	w.f.land(nil)
	return h.Hijack()
}

func (w *flightWriter) SetReadDeadline(t time.Time) error {
	return http.NewResponseController(w.w).SetReadDeadline(t)
}

func (w *flightWriter) SetWriteDeadline(t time.Time) error {
	return http.NewResponseController(w.w).SetWriteDeadline(t)
}

// context is what the handler of a flight runs on: it keeps the leader's
// values and ends when nobody waits for the flight, not when the leader
// alone leaves. follow is for an answer that goes to the leader's browser
// only; from then on the handler ends with that request too.
func (f *flight) context(leader context.Context) (ctx context.Context, follow func(), cancel context.CancelFunc) {
	ctx, cancel = context.WithCancel(context.WithoutCancel(leader))
	go func() {
		select {
		case <-f.gone:
			cancel()
		case <-ctx.Done():
		}
	}()
	follow = func() {
		if leader.Err() != nil {
			cancel()
			return
		}
		context.AfterFunc(leader, cancel)
	}
	return ctx, follow, cancel
}

func replay(w http.ResponseWriter, a *answer) {
	maps.Copy(w.Header(), a.header)
	w.WriteHeader(a.status)
	_, _ = w.Write(a.body)
}

// serveRead runs one screen read: shared with an identical one in flight,
// and without further sfcd calls once nobody waits.
func (s *Server) serveRead(w http.ResponseWriter, r *http.Request, ws *webSession, h func(http.ResponseWriter, *http.Request, *webSession)) {
	key := flightKey{login: ws.hash, uri: r.URL.RequestURI(), changes: s.flights.changes.Load()}
	f, leader := s.flights.join(key, r.Context())
	f.watch(r.Context())
	if !leader {
		select {
		case <-f.done:
		case <-r.Context().Done():
			return
		}
		if ws.over() {
			writeError(w, http.StatusUnauthorized, "session-expired", "log in again")
			return
		}
		if f.answer != nil {
			replay(w, f.answer)
			return
		}
		// Not shareable: read for this request alone.
		f = s.flights.newFlight(flightKey{}, r.Context())
		f.watch(r.Context())
	}
	// A panic leaves answer nil, and the others read for themselves.
	defer f.land(nil)
	reading := sfc.NewReading(f.stop, f.gone)
	ctx, follow, cancel := f.context(r.Context())
	defer cancel()
	fw := &flightWriter{w: w, f: f, header: w.Header().Clone(), follow: follow}
	// The answer carries it to the requests that joined this read too.
	s.markRead(fw.header, ws)
	started := time.Now()
	h(fw, r.WithContext(sfc.WithReading(ctx, reading)), ws)
	if s.readDone != nil {
		s.readDone(r.Pattern, reading.Calls())
	}
	if fw.direct {
		return
	}
	if elapsed := time.Since(started); elapsed > slowRead {
		s.log.Warn("slow read", "route", r.Pattern, "sfcdCalls", reading.Calls(), "noFreeConnection", reading.WaitedOut(), "elapsed", elapsed.Round(time.Millisecond))
	}
	fw.WriteHeader(http.StatusOK)
	if fw.direct {
		return
	}
	a := &answer{status: fw.status, header: fw.header, body: fw.body.Bytes()}
	// A failure after the leader's browser left may be its own leaving.
	if a.status >= 400 && r.Context().Err() != nil {
		f.land(nil)
	} else {
		f.land(a)
	}
	replay(w, a)
}
