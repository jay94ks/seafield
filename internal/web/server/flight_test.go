// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// flightProbe adds a read route whose handler waits for the test between
// two sfcd calls.
type flightProbe struct {
	runs    atomic.Int32
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	results []error // of the second call, per run
}

func newFlightProbe(f *fixture) *flightProbe {
	p := &flightProbe{entered: make(chan struct{}, 64), release: make(chan struct{}, 64)}
	f.srv.mux.HandleFunc("GET /api/v1/test/probe", f.srv.authed(func(w http.ResponseWriter, r *http.Request, ws *webSession) {
		ctx, cancel := f.srv.callCtx(r)
		defer cancel()
		n := p.runs.Add(1)
		call := func() error {
			return ws.do(ctx, func(ctx context.Context, c sfc.Conn) error { _, err := c.Whoami(ctx); return err })
		}
		first := call()
		p.entered <- struct{}{}
		<-p.release
		second := call()
		p.mu.Lock()
		p.results = append(p.results, second)
		p.mu.Unlock()
		if r.URL.Query().Has("stream") {
			w.(http.Flusher).Flush()
		}
		if first != nil || second != nil {
			f.srv.writeBackendError(w, ws, errorsFirst(first, second))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"run": n})
	}))
	return p
}

func errorsFirst(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

type probeAnswer struct {
	code int
	body string
}

func (f *fixture) get(ctx context.Context, hc *http.Client, uri string) <-chan probeAnswer {
	out := make(chan probeAnswer, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "GET", f.http.URL+uri, nil)
		resp, err := hc.Do(req)
		if err != nil {
			out <- probeAnswer{body: err.Error()}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		out <- probeAnswer{resp.StatusCode, strings.TrimSpace(string(b))}
	}()
	return out
}

// waiting blocks until n requests wait for flights in progress.
func waiting(t *testing.T, s *Server, n int) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		s.flights.mu.Lock()
		got := 0
		for _, fl := range s.flights.m {
			for _, ctx := range fl.waiters {
				if ctx.Err() == nil {
					got++
				}
			}
		}
		s.flights.mu.Unlock()
		if got == n {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%d requests wait, want %d", got, n)
		}
	}
}

func TestIdenticalReadsShareOneFlight(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	p := newFlightProbe(f)
	ctx := context.Background()
	const uri = "/api/v1/test/probe?x=1"

	a, b := f.get(ctx, f.hc, uri), f.get(ctx, f.hc, uri)
	<-p.entered
	waiting(t, f.srv, 2)
	p.release <- struct{}{}
	ra, rb := <-a, <-b
	if ra != rb || ra.code != 200 || p.runs.Load() != 1 {
		t.Fatal("not shared", ra, rb, p.runs.Load())
	}

	// Another query, and another login, read for themselves.
	other := *f.hc
	other.Jar, _ = cookiejar.New(nil)
	mine := f.hc
	f.hc = &other
	fakeLogin(t, f, "alice")
	f.hc = mine
	a, b = f.get(ctx, mine, uri), f.get(ctx, &other, uri)
	c := f.get(ctx, mine, "/api/v1/test/probe?x=2")
	for range 3 {
		<-p.entered
	}
	for range 3 {
		p.release <- struct{}{}
	}
	for _, ch := range []<-chan probeAnswer{a, b, c} {
		if r := <-ch; r.code != 200 {
			t.Fatal(r)
		}
	}

	// An error is shared, and not kept.
	runs := p.runs.Load()
	a = f.get(ctx, mine, uri)
	<-p.entered
	b = f.get(ctx, mine, uri)
	waiting(t, f.srv, 2)
	fake.FailNext("whoami", sfc.CodeUnavailable)
	p.release <- struct{}{}
	if ra, rb = <-a, <-b; ra != rb || ra.code != 503 {
		t.Fatal("error not shared", ra, rb)
	}
	a = f.get(ctx, mine, uri)
	<-p.entered
	p.release <- struct{}{}
	if ra = <-a; ra.code != 200 || p.runs.Load() != runs+2 {
		t.Fatal("error kept", ra, p.runs.Load())
	}

	// A read begun before a write is not joined after it.
	runs = p.runs.Load()
	a = f.get(ctx, mine, uri)
	<-p.entered
	f.srv.flights.changed()
	b = f.get(ctx, mine, uri)
	<-p.entered
	p.release <- struct{}{}
	p.release <- struct{}{}
	<-a
	<-b
	if p.runs.Load() != runs+2 {
		t.Fatal("joined a stale read")
	}
}

func TestAbandonedReadStartsNoFurtherCall(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	p := newFlightProbe(f)
	calls := make(chan int, 64)
	f.srv.readDone = func(route string, n int) {
		if route == "GET /api/v1/test/probe" {
			calls <- n
		}
	}

	// Ten page changes in a row: each read is left while its first call is
	// done, and none makes its second.
	for i := range 10 {
		ctx, cancel := context.WithCancel(context.Background())
		a := f.get(ctx, f.hc, "/api/v1/test/probe")
		<-p.entered
		cancel()
		<-a
		waiting(t, f.srv, 0)
		p.release <- struct{}{}
		if n := <-calls; n != 1 {
			t.Fatalf("read %d made %d calls after its browser left", i, n)
		}
	}

	// While another request waits for the result, the read goes on.
	ctx, cancel := context.WithCancel(context.Background())
	a := f.get(ctx, f.hc, "/api/v1/test/probe")
	<-p.entered
	b := f.get(context.Background(), f.hc, "/api/v1/test/probe")
	waiting(t, f.srv, 2)
	cancel()
	<-a
	waiting(t, f.srv, 1)
	p.release <- struct{}{}
	if r, n := <-b, <-calls; r.code != 200 || n != 2 {
		t.Fatal(r, n)
	}
}

func TestLogoutDuringSharedRead(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	p := newFlightProbe(f)
	a := f.get(context.Background(), f.hc, "/api/v1/test/probe")
	<-p.entered
	b := f.get(context.Background(), f.hc, "/api/v1/test/probe")
	waiting(t, f.srv, 2)
	if code, _ := f.do("POST", "/api/v1/auth/logout", map[string]any{}); code != 204 {
		t.Fatal("logout", code)
	}
	p.release <- struct{}{}
	for _, ch := range []<-chan probeAnswer{a, b} {
		if r := <-ch; r.code != 401 {
			t.Fatal("answered after logout", r)
		}
	}
}

func TestStreamedAnswerIsNotShared(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	p := newFlightProbe(f)
	const uri = "/api/v1/test/probe?stream=1"
	a := f.get(context.Background(), f.hc, uri)
	<-p.entered
	b := f.get(context.Background(), f.hc, uri)
	waiting(t, f.srv, 2)
	p.release <- struct{}{}
	<-p.entered // the second request reads for itself
	p.release <- struct{}{}
	if ra, rb := <-a, <-b; ra.code != 200 || rb.code != 200 || ra.body == rb.body {
		t.Fatal(ra, rb)
	}
}

// A handler that reads its context itself (the version of sfcd on
// GET /system/settings) is not failed by the leader leaving: its context
// lasts as long as somebody waits.
func TestSharedReadOutlivesItsLeader(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	entered, release := make(chan struct{}, 4), make(chan struct{})
	seen := make(chan error, 4)
	f.srv.mux.HandleFunc("GET /api/v1/test/context", f.srv.authed(func(w http.ResponseWriter, r *http.Request, _ *webSession) {
		entered <- struct{}{}
		<-release
		writeJSON(w, http.StatusOK, map[string]any{"connected": r.Context().Err() == nil})
		if r.URL.Query().Has("abandoned") {
			<-r.Context().Done()
			seen <- r.Context().Err()
		}
	}))
	const uri = "/api/v1/test/context"

	ctx, cancel := context.WithCancel(context.Background())
	a := f.get(ctx, f.hc, uri)
	<-entered
	b := f.get(context.Background(), f.hc, uri)
	waiting(t, f.srv, 2)
	cancel()
	<-a
	waiting(t, f.srv, 1)
	release <- struct{}{}
	if r := <-b; r.code != 200 || r.body != `{"connected":true}` {
		t.Fatal(r)
	}

	// With nobody left the context ends.
	ctx, cancel = context.WithCancel(context.Background())
	a = f.get(ctx, f.hc, uri+"?abandoned=1")
	<-entered
	cancel()
	<-a
	release <- struct{}{}
	select {
	case <-seen:
	case <-time.After(5 * time.Second):
		t.Fatal("context of an abandoned read did not end")
	}
}

// An answer that goes straight to the leader's browser ends with that
// browser, whether it leaves afterwards or had already left.
func TestDirectAnswerEndsWithItsBrowser(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	entered, release := make(chan struct{}, 4), make(chan struct{}, 4)
	ended := make(chan error, 4)
	f.srv.mux.HandleFunc("GET /api/v1/test/stream", f.srv.authed(func(w http.ResponseWriter, r *http.Request, _ *webSession) {
		entered <- struct{}{}
		<-release
		w.(http.Flusher).Flush()
		if r.URL.Query().Has("left") && r.Context().Err() == nil {
			ended <- errors.New("live after its browser left")
			return
		}
		select {
		case <-r.Context().Done():
			ended <- nil
		case <-time.After(5 * time.Second):
			ended <- errors.New("stream did not end")
		}
	}))
	const uri = "/api/v1/test/stream"

	ctx, cancel := context.WithCancel(context.Background())
	a := f.get(ctx, f.hc, uri)
	<-entered
	release <- struct{}{}
	for f.flightCount() != 0 { // the flush has happened
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-a
	if err := <-ended; err != nil {
		t.Fatal(err)
	}

	// The leader left while another request waited, then the answer goes
	// direct. The follower reads for itself.
	ctx, cancel = context.WithCancel(context.Background())
	a = f.get(ctx, f.hc, uri+"?left=1")
	<-entered
	bctx, stop := context.WithCancel(context.Background())
	b := f.get(bctx, f.hc, uri+"?left=1")
	waiting(t, f.srv, 2)
	cancel()
	<-a
	waiting(t, f.srv, 1)
	release <- struct{}{}
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	<-entered
	stop()
	release <- struct{}{}
	<-b
	<-ended
}

func (f *fixture) flightCount() int {
	f.srv.flights.mu.Lock()
	defer f.srv.flights.mu.Unlock()
	return len(f.srv.flights.m)
}

// How many sfcd calls each screen read makes on the default fixture. A
// route that needs more has grown a per-item read.
func TestReadCallBounds(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	var got atomic.Int32
	f.srv.readDone = func(_ string, n int) { got.Store(int32(n)) }
	for _, c := range []struct {
		uri   string
		bound int
	}{
		{"/api/v1/auth/session", 2},
		{"/api/v1/system/settings?only=restore", 1},
		{"/api/v1/nodes", 6},
		{"/api/v1/nodes/summary", 1},
		{"/api/v1/dns/domains", 6},
		{"/api/v1/dashboard", 1},
		{"/api/v1/home", 17},
		{"/api/v1/ingress", 12},
		{"/api/v1/ingress/blocks", 8},
		{"/api/v1/ingress/health", 4},
		{"/api/v1/ingress/holds", 4},
		{"/api/v1/storage", 2},
		{"/api/v1/tenants", 1},
		{"/api/v1/users", 1},
		{"/api/v1/raft", 1},
		{"/api/v1/t/shop/apps", 1},
		{"/api/v1/t/shop/resources", 3},
		{"/api/v1/t/shop/volumes", 10},
		{"/api/v1/t/shop/volumes?writer=mysql-data", 4},
	} {
		got.Store(-1)
		code, _ := f.do("GET", c.uri, nil)
		n := int(got.Load())
		if code != 200 {
			t.Errorf("%s: status %d", c.uri, code)
		}
		if n > c.bound {
			t.Errorf("%s: %d calls, bound %d", c.uri, n, c.bound)
		}
	}
}
