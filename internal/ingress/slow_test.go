// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"
)

func (l *lockedLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// slowCapture lowers the threshold and captures the log for one test. Call it
// before anything that serves, so that it is restored after all of it closed.
func slowCapture(t *testing.T, after time.Duration) *lockedLog {
	t.Helper()
	log := &lockedLog{}
	previous, threshold := slog.Default(), slowAfter
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	slowAfter = after
	t.Cleanup(func() { slog.SetDefault(previous); slowAfter = threshold })
	return log
}

func waitLog(t *testing.T, log *lockedLog, want ...string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		text := log.text()
		missing := ""
		for _, w := range want {
			if !strings.Contains(text, w) {
				missing = w
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q in:\n%s", missing, text)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Every phase a proxied request can stall in is named while it waits and again
// when it ends; a quick request and a long event stream write nothing.
func TestSlowRequestNamesThePhaseItWaitsIn(t *testing.T) {
	const stall = 300 * time.Millisecond
	log := slowCapture(t, 100*time.Millisecond)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/first":
			time.Sleep(stall)
		case "/response":
			w.(http.Flusher).Flush()
			time.Sleep(stall)
		case "/body":
			_, _ = io.Copy(io.Discard, r.Body)
		case "/write":
			chunk := make([]byte, 64<<10)
			for range 512 {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		case "/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			time.Sleep(stall)
		}
	}))
	defer backend.Close()
	target, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if ctx.Value(dialStall{}) != nil {
			time.Sleep(stall)
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = transport
	m := &Manager{}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dial" {
			r = r.WithContext(context.WithValue(r.Context(), dialStall{}, true))
		}
		slow, w, r := m.watchSlow(w, r)
		defer slow.end()
		slow.name("route-1", "api")
		proxy.ServeHTTP(w, r)
	}))
	defer front.Close()
	get := func(path string) {
		t.Helper()
		response, err := http.Get(front.URL + path + "?secret=1")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}
	get("/quick")
	get("/sse")
	if text := log.text(); strings.Contains(text, "slow request") {
		t.Fatal(text)
	}
	get("/dial")
	waitLog(t, log, "still waiting in backend dial", "done in")
	get("/first")
	waitLog(t, log, "still waiting in first byte")
	get("/response")
	waitLog(t, log, "still waiting in response from backend")

	body, sender := io.Pipe()
	go func() {
		_, _ = sender.Write([]byte("a"))
		time.Sleep(stall)
		sender.Close()
	}()
	response, err := http.Post(front.URL+"/body", "text/plain", body)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	waitLog(t, log, "still waiting in request body read")

	// A client that takes nothing.
	c, err := net.Dial("tcp", strings.TrimPrefix(front.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.(*net.TCPConn).SetReadBuffer(4 << 10)
	if _, err = io.WriteString(c, "GET /write HTTP/1.1\r\nHost: g.test\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	waitLog(t, log, "still waiting in response write to client", `host=\"g.test\" route=route-1 service=api proto=h1`)
	c.Close()
	if text := log.text(); strings.Contains(text, "secret") || strings.Contains(text, "/first") {
		t.Fatal("path or query in the log:", text)
	}
}

type dialStall struct{}

// slowGrant stalls a granted dial before and after its request is sent.
type slowGrant struct {
	grantDeps
	app          string
	open, answer time.Duration
}

func (d *slowGrant) DialGrant(ctx context.Context, _ BackendSpec) (net.Conn, error) {
	// Health checks dial too: only a request's dial stalls, past the spec's
	// dial timeout.
	if slowFrom(ctx) != nil {
		time.Sleep(d.open)
		GrantSent(ctx)
		time.Sleep(d.answer)
		ctx = context.WithoutCancel(ctx)
	}
	return (&net.Dialer{}).DialContext(ctx, "tcp", d.app)
}

// Through the gateway: the two halves of a connection to another node, and the
// wait for a free slot.
func TestSlowRequestThroughTheGateway(t *testing.T) {
	const stall = 300 * time.Millisecond
	log := slowCapture(t, 100*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	release := make(chan struct{})
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			<-release
		}
	}))
	t.Cleanup(app.Close)
	for _, v := range []struct {
		open, answer time.Duration
		want         string
	}{{stall, 0, "sfcp open"}, {0, stall, "sfcp answer"}} {
		deps := &slowGrant{grantDeps: grantDeps{boundaryDependencies: boundaryDependencies{}}, app: app.Listener.Addr().String(), open: v.open, answer: v.answer}
		address := startGrantOnly(t, ctx, deps, RouteLimits{TimeoutMS: 30_000, IdleMS: 30_000, ResponseMS: 20_000, BodyBytes: 1024, Requests: 1})
		do := func(path string) {
			r, _ := http.NewRequest(http.MethodGet, "http://"+address.String()+path, nil)
			r.Host = "g.test"
			response, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(r)
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
		}
		do("/")
		waitLog(t, log, "still waiting in "+v.want, "route=")
		if v.answer == 0 {
			continue
		}
		done := make(chan struct{}, 2)
		for range 2 {
			go func() { do("/hold"); done <- struct{}{} }()
		}
		waitLog(t, log, "still waiting in queue")
		close(release)
		<-done
		<-done
	}
}

// At most slowLines lines are written in a window; the rest are counted.
func TestSlowRequestLinesAreBounded(t *testing.T) {
	log := slowCapture(t, time.Second)
	var l slowLog
	for range slowLines + 5 {
		l.line("done in", "1ms")
	}
	if n := strings.Count(log.text(), "slow request"); n != slowLines {
		t.Fatal(n)
	}
	l.reset()
	waitLog(t, log, "5 more slow request lines not written")
}
