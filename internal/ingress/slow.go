// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// A request that spends more than slowAfter in the gateway is logged with the
// phase it is waiting in, and again when it ends, with the time each phase
// took. No path, query, header or client address is written. An event stream or
// an upgraded connection stops being watched once its response headers are out.

var slowAfter = 3 * time.Second

// slowLines bounds the lines written in one slowWindow; the rest are counted.
const (
	slowLines  = 20
	slowWindow = time.Minute
)

type slowPhase int

const (
	phaseRouting slowPhase = iota
	phaseQueue
	phaseDial
	phaseSFCPOpen
	phaseSFCPAnswer
	phaseFirstByte
	phaseResponse
	slowPhases
)

var slowPhaseNames = [slowPhases]string{"routing", "queue", "backend dial", "sfcp open", "sfcp answer", "first byte", "response from backend"}

type slowTrace struct {
	log         *slowLog
	after       time.Duration
	host, proto string
	conn        uint64
	connOpened  time.Time
	arrived     time.Time

	mu      sync.Mutex
	route   string
	service string
	phase   slowPhase
	since   time.Time
	spent   [slowPhases]time.Duration
	// reading and writing are when the current read of the request body and
	// write to the client began; zero when none is in progress.
	reading, writing time.Time
	body, write      time.Duration
	done             bool
	timer            *time.Timer
}

type slowKey struct{}

func slowFrom(ctx context.Context) *slowTrace {
	t, _ := ctx.Value(slowKey{}).(*slowTrace)
	return t
}

// watchSlow starts watching r. The caller serves the returned writer and
// request, and calls end.
func (m *Manager) watchSlow(w http.ResponseWriter, r *http.Request) (*slowTrace, http.ResponseWriter, *http.Request) {
	now := time.Now()
	t := &slowTrace{log: &m.slow, after: slowAfter, host: r.Host, proto: "h1", arrived: now, since: now}
	switch r.ProtoMajor {
	case 2:
		t.proto = "h2"
	case 3:
		t.proto = "h3"
	}
	if c, ok := r.Context().Value(gatewayConnectionKey{}).(*gatewayConn); ok {
		t.conn, t.connOpened = c.id, c.opened
	}
	t.timer = time.AfterFunc(t.after, t.waiting)
	ctx := context.WithValue(r.Context(), slowKey{}, t)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GetConn:              func(string) { t.enter(phaseDial) },
		GotConn:              func(httptrace.GotConnInfo) { t.enter(phaseFirstByte) },
		GotFirstResponseByte: func() { t.enter(phaseResponse) },
	})
	r = r.WithContext(ctx)
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = &slowBody{ReadCloser: r.Body, t: t}
	}
	return t, &slowWriter{ResponseWriter: w, t: t}, r
}

func (t *slowTrace) enterLocked(p slowPhase, now time.Time) {
	t.spent[t.phase] += now.Sub(t.since)
	t.phase, t.since = p, now
}

func (t *slowTrace) enter(p slowPhase) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.enterLocked(p, time.Now())
	t.mu.Unlock()
}

// step enters p only while the request is still waiting for its backend
// connection: a dial outlives the request it started for when another
// connection serves it first.
func (t *slowTrace) step(p slowPhase) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.phase == phaseDial || t.phase == phaseSFCPOpen || t.phase == phaseSFCPAnswer {
		t.enterLocked(p, time.Now())
	}
	t.mu.Unlock()
}

func (t *slowTrace) name(route, service string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.route, t.service = route, service
	t.mu.Unlock()
}

// GrantSent records that the request for a granted backend connection has been
// sent to the backend's node, which has yet to answer it.
func GrantSent(ctx context.Context) { slowFrom(ctx).step(phaseSFCPAnswer) }

func (t *slowTrace) waiting() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return
	}
	now := time.Now()
	name := slowPhaseNames[t.phase]
	switch {
	case !t.writing.IsZero():
		name = "response write to client"
	case !t.reading.IsZero() && t.phase != phaseResponse:
		name = "request body read"
	}
	t.log.line("still waiting in "+name+" after", t.fieldsLocked(now))
}

// end stops watching and writes the line of a request that was slow.
func (t *slowTrace) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return
	}
	t.done = true
	t.timer.Stop()
	if now := time.Now(); now.Sub(t.arrived) >= t.after {
		t.log.line("done in", t.fieldsLocked(now))
	}
}

func (t *slowTrace) fieldsLocked(now time.Time) string {
	spent := t.spent
	spent[t.phase] += now.Sub(t.since)
	body, write := t.body, t.write
	if !t.reading.IsZero() {
		body += now.Sub(t.reading)
	}
	if !t.writing.IsZero() {
		write += now.Sub(t.writing)
	}
	ms := func(d time.Duration) int64 { return d.Milliseconds() }
	var age time.Duration
	if !t.connOpened.IsZero() {
		age = t.arrived.Sub(t.connOpened)
	}
	host := t.host
	if len(host) > 253 {
		host = host[:253]
	}
	return fmt.Sprintf("%dms: host=%q route=%s service=%s proto=%s conn=%d conn-age=%dms arrived=%s routing=%dms queue=%dms dial=%dms sfcp-open=%dms sfcp-answer=%dms body-read=%dms first-byte=%dms response=%dms client-write=%dms",
		ms(now.Sub(t.arrived)), host, t.route, t.service, t.proto, t.conn, ms(age), t.arrived.UTC().Format("15:04:05.000Z"),
		ms(spent[phaseRouting]), ms(spent[phaseQueue]), ms(spent[phaseDial]+spent[phaseSFCPOpen]+spent[phaseSFCPAnswer]), ms(spent[phaseSFCPOpen]), ms(spent[phaseSFCPAnswer]),
		ms(body), ms(spent[phaseFirstByte]), ms(spent[phaseResponse]), ms(write))
}

type slowBody struct {
	io.ReadCloser
	t *slowTrace
}

func (b *slowBody) Read(p []byte) (int, error) {
	start := time.Now()
	b.t.mu.Lock()
	b.t.reading = start
	b.t.mu.Unlock()
	n, err := b.ReadCloser.Read(p)
	b.t.mu.Lock()
	b.t.reading = time.Time{}
	b.t.body += time.Since(start)
	b.t.mu.Unlock()
	return n, err
}

type slowWriter struct {
	http.ResponseWriter
	t     *slowTrace
	wrote bool
}

func (w *slowWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *slowWriter) header(status int) {
	if w.wrote || status < 200 && status != http.StatusSwitchingProtocols {
		return
	}
	w.wrote = true
	media, _, _ := strings.Cut(w.Header().Get("Content-Type"), ";")
	if status == http.StatusSwitchingProtocols || strings.EqualFold(strings.TrimSpace(media), "text/event-stream") {
		w.t.end()
		return
	}
	w.t.enter(phaseResponse)
}

func (w *slowWriter) WriteHeader(status int) {
	w.header(status)
	w.ResponseWriter.WriteHeader(status)
}

func (w *slowWriter) writing(f func()) {
	start := time.Now()
	w.t.mu.Lock()
	w.t.writing = start
	w.t.mu.Unlock()
	f()
	w.t.mu.Lock()
	w.t.writing = time.Time{}
	w.t.write += time.Since(start)
	w.t.mu.Unlock()
}

func (w *slowWriter) Write(p []byte) (n int, err error) {
	w.header(http.StatusOK)
	w.writing(func() { n, err = w.ResponseWriter.Write(p) })
	return n, err
}

func (w *slowWriter) FlushError() (err error) {
	w.header(http.StatusOK)
	w.writing(func() { err = http.NewResponseController(w.ResponseWriter).Flush() })
	return err
}

func (w *slowWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.t.end()
	}
	return conn, rw, err
}

// slowLog bounds the slow request lines of one node.
type slowLog struct {
	mu            sync.Mutex
	lines, missed int
}

func (l *slowLog) line(what, fields string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lines == 0 {
		time.AfterFunc(slowWindow, l.reset)
	}
	if l.lines >= slowLines {
		l.missed++
		return
	}
	l.lines++
	logsub.Infof(logsub.Ingress, "ingress: slow request %s %s", what, fields)
}

func (l *slowLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.missed > 0 {
		logsub.Infof(logsub.Ingress, "ingress: %d more slow request lines not written in the last minute", l.missed)
	}
	l.lines, l.missed = 0, 0
}
