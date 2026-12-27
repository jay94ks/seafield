// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedLog) cuts() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for line := range strings.Lines(l.b.String()) {
		if strings.Contains(line, " cut after ") {
			out = append(out, line)
		}
	}
	return out
}

// A response that breaks off after its headers is logged once with the app,
// route, backend and reason; a client that leaves is not.
func TestIngressLogsACutResponseOnce(t *testing.T) {
	log := &lockedLog{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	defer slog.SetDefault(previous)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("part"))
		w.(http.Flusher).Flush()
		if r.URL.Path == "/closed" {
			panic(http.ErrAbortHandler)
		}
		<-r.Context().Done()
	}))
	defer backend.Close()
	addr := netip.MustParseAddrPort(strings.TrimPrefix(backend.URL, "http://"))
	s := Spec{Schema: 1, Owner: "owner", Listeners: []Listener{{ID: "http", Address: ingressPort(t)}}, Routes: []Route{{ID: "r", Host: "app.test", Prefix: "/", Service: "api"}}, Services: []Service{{ID: "api", Backends: []BackendSpec{{ID: "a", Task: "workload/task/a", Network: "net", Generation: 1, Address: addr.Addr(), Port: addr.Port(), Weight: 1, Capacity: 4, HealthPath: "/health"}}}}, MaxRequests: 4, MaxConnections: 8, MaxHeaderBytes: 1024, BufferBytes: 1 << 20, MaxBodyBytes: 1024, RequestTimeoutMS: 700, DialTimeoutMS: 100, ResponseHeaderTimeoutMS: 500, HealthIntervalMS: 50}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	const key = "ingress/app/a"
	serveDirect(t, m, &s)
	if err := m.Reconcile(ctx, key, 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	for {
		o, err := m.Observe(key)
		if err != nil {
			t.Fatal(err)
		}
		if o.Ready {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	c := http.Client{Transport: transport}
	get := func(path string, leave bool) {
		t.Helper()
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+s.Listeners[0].Address+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "app.test"
		response, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if !leave {
			_, _ = io.Copy(io.Discard, response.Body)
		}
		response.Body.Close()
		for {
			o, err := m.Observe(key)
			if err != nil {
				t.Fatal(err)
			}
			if o.Requests == 0 {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("request did not end", ctx.Err())
			case <-time.After(time.Millisecond):
			}
		}
	}
	get("/gone", true)
	if lines := log.cuts(); len(lines) != 0 {
		t.Fatal("a client that left was logged", lines)
	}
	get("/closed", false)
	get("/slow", false)
	lines := log.cuts()
	if len(lines) != 2 {
		t.Fatal("want one line per cut", lines)
	}
	for at, reason := range []string{"backend-closed", "route-timeout"} {
		for _, part := range []string{"route tree/", "backend a ", reason} {
			if !strings.Contains(lines[at], part) {
				t.Fatal("line lacks", part, lines[at])
			}
		}
	}
}

func TestCutKind(t *testing.T) {
	live := context.Background()
	left, leave := context.WithCancel(live)
	leave()
	idle, cancel := context.WithCancelCause(live)
	cancel(errIdleTimeout)
	for _, c := range []struct {
		ctx, client context.Context
		upstream    error
		want        string
	}{
		{idle, live, context.Canceled, "response-idle"},
		{left, left, context.Canceled, "client-gone"},
		{left, live, context.Canceled, "closed-by-gateway"},
		{live, live, &quic.ApplicationError{}, "node-connection-lost"},
		{live, live, &quic.IdleTimeoutError{}, "node-connection-lost"},
		{live, live, io.ErrUnexpectedEOF, "backend-closed"},
		{live, live, &quic.StreamError{}, "backend-closed"},
		{live, live, nil, "client-gone"},
		{live, live, errors.New("reset"), "backend-closed"},
	} {
		if got := cutKind(c.ctx, c.client, c.upstream); got != c.want {
			t.Fatal(c.upstream, got, c.want)
		}
	}
}
