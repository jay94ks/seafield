// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// leaveBackend answers with its name; /slow answers once slow is closed.
func leaveBackend(t *testing.T, name string, slow <-chan struct{}) netip.AddrPort {
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Backend", name)
		switch r.URL.Path {
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: 1\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/slow":
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-slow:
				_, _ = io.WriteString(w, "done")
			case <-r.Context().Done():
			}
		case "/upload":
			_, _ = io.Copy(io.Discard, r.Body)
		case "/socket":
			c, buffered, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer c.Close()
			_, _ = buffered.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: test\r\n\r\n")
			if buffered.Flush() == nil {
				_, _ = io.Copy(io.Discard, buffered)
			}
		}
	}))
	t.Cleanup(b.Close)
	return netip.MustParseAddrPort(strings.TrimPrefix(b.URL, "http://"))
}

type leaveFixture struct {
	t      *testing.T
	m      *Manager
	listen string
	slow   chan struct{}
	trust  *tls.Config
	spec   func(binding uint64, draining, successor bool) Spec
}

const leaveKey = "ingress/app/a"

func newLeaveFixture(t *testing.T, successorUp, overTLS bool) *leaveFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	f := &leaveFixture{t: t, listen: ingressPort(t), slow: make(chan struct{})}
	before := leaveBackend(t, "old", f.slow)
	after := leaveBackend(t, "new", f.slow)
	if !successorUp {
		after = netip.MustParseAddrPort(ingressPort(t))
	}
	f.spec = func(binding uint64, draining, successor bool) Spec {
		row := func(at netip.AddrPort, generation uint64) BackendSpec {
			return BackendSpec{ID: "a", Task: "workload/task/a", Network: "net", Generation: generation, Revision: generation, Address: at.Addr(), Port: at.Port(), Weight: 1, Capacity: 8, HealthPath: "/health"}
		}
		backends := []BackendSpec{row(before, 1)}
		backends[0].Draining = draining
		if successor {
			backends = append(backends, row(after, 2))
		}
		limits := &RouteLimits{TimeoutMS: 50_000, IdleMS: 50_000, ResponseMS: 1000, BodyBytes: 1024, Requests: 8}
		return Spec{Schema: 1, Owner: "owner", Tenant: "tenant", App: "app-1", DynamicBackends: true, BindingRevision: binding, Listeners: []Listener{{ID: "http", Address: f.listen, TLS: overTLS}}, Routes: []Route{{ID: "r", Host: "example.test", Prefix: "/", Service: "api", Limits: limits}}, Services: []Service{{ID: "api", Source: &ServiceSource{Service: "api", Port: 80}, Backends: backends}}, MaxRequests: 8, MaxConnections: 16, MaxHeaderBytes: 1024, BufferBytes: 1 << 20, MaxBodyBytes: 1024, RequestTimeoutMS: 5000, DialTimeoutMS: 100, ResponseHeaderTimeoutMS: 500, HealthIntervalMS: 50}
	}
	cert, trust := ingressCertificate(t)
	f.trust = trust
	m, err := openWithCertificates(ctx, filepath.Join(t.TempDir(), "ingress.db"), &backendTestDependencies{held: map[string]BackendSpec{}}, cert)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
		cancel()
	})
	m.realtimeLeave = 300 * time.Millisecond
	f.m = m
	s := f.spec(1, false, false)
	serveDirect(t, m, &s)
	f.reconcile(1, s)
	f.until("ready", func(o Observation) bool { return o.Ready })
	return f
}

func (f *leaveFixture) reconcile(revision uint64, s Spec) {
	f.t.Helper()
	if err := f.m.Reconcile(f.t.Context(), leaveKey, revision, 1, &s); err != nil {
		f.t.Fatal(err)
	}
}

func (f *leaveFixture) until(what string, ok func(Observation) bool) {
	f.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		o, err := f.m.Observe(leaveKey)
		if err != nil {
			f.t.Fatal(err)
		}
		if ok(o) {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("%s: %+v", what, o)
		}
	}
}

func (f *leaveFixture) open(path, extra string) (*http.Response, <-chan error) {
	f.t.Helper()
	c, err := net.Dial("tcp", f.listen)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.Close() })
	if _, err = io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: example.test\r\n"+extra+"\r\n"); err != nil {
		f.t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(c)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		f.t.Fatal(path, err)
	}
	_ = c.SetReadDeadline(time.Time{})
	ended := make(chan error, 1)
	go func() {
		var body io.Reader = response.Body
		if response.StatusCode == http.StatusSwitchingProtocols {
			body = reader
		}
		_, err := io.Copy(io.Discard, body)
		ended <- err
	}()
	return response, ended
}

func isOpen(ended <-chan error, wait time.Duration) bool {
	select {
	case <-ended:
		return false
	case <-time.After(wait):
		return true
	}
}

// Open streams and sockets do not hold a leaving backend: they end once its
// successor serves, an ordinary request finishes, and the backend is drained.
func TestRealtimeLeavesDrainingBackend(t *testing.T) {
	f := newLeaveFixture(t, true, false)
	_, stream := f.open("/events", "")
	_, socket := f.open("/socket", "Connection: Upgrade\r\nUpgrade: test\r\n")
	_, slow := f.open("/slow", "")
	if !isOpen(stream, 700*time.Millisecond) || !isOpen(socket, 0) {
		t.Fatal("a realtime connection ended while its backend stays")
	}
	f.reconcile(1, f.spec(2, true, true))
	if isOpen(stream, 10*time.Second) || isOpen(socket, 10*time.Second) {
		t.Fatal("a realtime connection outlived its leaving backend")
	}
	if !isOpen(slow, 700*time.Millisecond) {
		t.Fatal("an ordinary request was cut")
	}
	response, again := f.open("/events", "")
	if got := response.Header.Get("X-Backend"); got != "new" {
		t.Fatal("the next stream went to", got, response.Status, response.Header)
	}
	close(f.slow)
	if err := <-slow; err != nil {
		t.Fatal("the ordinary request did not finish:", err)
	}
	f.until("old generation drained", func(o Observation) bool {
		return slices.ContainsFunc(o.DrainedBackends, func(b BackendObservation) bool { return b.Generation == 1 })
	})
	if !isOpen(again, 700*time.Millisecond) {
		t.Fatal("the stream on the new backend was cut")
	}
}

// A backend that does not drain keeps its realtime connections, whether or not
// another one is declared beside it or serves already.
func TestRealtimeStaysWhileBackendIsNotDraining(t *testing.T) {
	for _, successorUp := range []bool{false, true} {
		f := newLeaveFixture(t, successorUp, false)
		_, stream := f.open("/events", "")
		// A surge: the new copy stands beside the one that serves.
		next := f.spec(2, false, true)
		next.Services[0].Backends[1].ID = "b"
		f.reconcile(1, next)
		if !isOpen(stream, 4*time.Second) {
			t.Fatal("a stream was cut while its backend stays, successor serving:", successorUp)
		}
	}
}

// A backend that drains with no other one serving is being stopped: its stream
// and socket end at once, with or without a successor declared, and an
// ordinary request stays.
func TestRealtimeEndsWhenBackendStops(t *testing.T) {
	for _, declared := range []bool{false, true} {
		f := newLeaveFixture(t, false, false)
		f.m.realtimeLeave = 0
		_, stream := f.open("/events", "")
		_, socket := f.open("/socket", "Connection: Upgrade\r\nUpgrade: test\r\n")
		_, slow := f.open("/slow", "")
		start := time.Now()
		f.reconcile(1, f.spec(2, true, declared))
		if isOpen(stream, 10*time.Second) || isOpen(socket, 10*time.Second) {
			t.Fatal("a realtime connection held a stopping backend, successor declared:", declared)
		}
		if took := time.Since(start); took > 4*time.Second {
			t.Fatal("ended after", took)
		}
		if !isOpen(slow, 700*time.Millisecond) {
			t.Fatal("an ordinary request was cut")
		}
		close(f.slow)
		<-slow
	}
}

// An ingress that drains ends its realtime connections and is gone.
func TestRealtimeLeavesDrainingIngress(t *testing.T) {
	f := newLeaveFixture(t, true, false)
	_, stream := f.open("/events", "")
	s := f.spec(2, false, false)
	s.Lifecycle.Drain, s.Lifecycle.Nonce = true, [16]byte{1}
	f.reconcile(2, s)
	if isOpen(stream, 10*time.Second) {
		t.Fatal("a stream outlived its ingress")
	}
	f.until("gone", func(o Observation) bool {
		if !o.Gone {
			f.reconcile(2, s)
		}
		return o.Gone
	})
}

// The clients of a leaving backend do not all connect again at once.
func TestRealtimeLeaveIsSpread(t *testing.T) {
	m := &Manager{}
	i := &instance{manager: m, key: leaveKey, flows: map[uint64]activeFlow{}}
	i.record.Spec.Lifecycle.Drain = true
	ended := map[uint64]bool{}
	for id := range uint64(100) {
		i.flows[id] = activeFlow{realtime: true, at: pinnedTo{"api", "a", 1}, cancel: func() { ended[id] = true }}
	}
	start := time.Now()
	last := 0
	for _, step := range []struct {
		after    time.Duration
		min, max int
	}{{0, 0, 0}, {realtimeLeave - time.Millisecond, 0, 0}, {realtimeLeave, 1, 20}, {realtimeLeave * 5 / 4, 40, 60}, {realtimeLeave * 3 / 2, 100, 100}} {
		i.endLeaving(start.Add(step.after))
		if n := len(ended); n < step.min || n > step.max || n < last {
			t.Fatalf("%d ended after %v", n, step.after)
		}
		last = len(ended)
	}
}

// A draining backend that keeps requests is named once with its oldest one,
// and once more when they are gone.
func TestDrainingBackendNamesItsRequests(t *testing.T) {
	f := newLeaveFixture(t, true, false)
	_, slow := f.open("/slow", "")
	f.reconcile(1, f.spec(2, true, true))
	f.until("draining", func(o Observation) bool { return len(o.Backends) == 1 && o.Backends[0].Generation == 2 })
	at := pinnedTo{"api", "a", 1}
	i := f.m.instances[leaveKey]
	note := func(after time.Duration) string {
		i.mu.Lock()
		defer i.mu.Unlock()
		var line bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&line, nil)))
		defer slog.SetDefault(previous)
		i.noteLeaving(time.Now().Add(after))
		return line.String()
	}
	if line := note(0); line != "" {
		t.Fatal("logged early:", line)
	}
	if line := note(leavingNoteAfter + time.Second); !strings.Contains(line, "still has 1 request(s): 1 running") || !strings.Contains(line, "ordinary") {
		t.Fatal("line", line)
	}
	if line := note(leavingNoteAfter + 2*time.Second); line != "" {
		t.Fatal("logged twice:", line)
	}
	close(f.slow)
	<-slow
	f.until("drained", func(o Observation) bool { return len(o.DrainedBackends) == 1 })
	i.mu.Lock()
	defer i.mu.Unlock()
	i.noteLeaving(time.Now())
	if i.leaving[at] != nil {
		t.Fatal("a drained backend is still tracked")
	}
}

// Over HTTP/2 only the stream to the leaving backend ends: the client's
// connection stays and carries its other requests and its next stream.
func TestRealtimeLeaveKeepsHTTP2Connection(t *testing.T) {
	f := newLeaveFixture(t, true, true)
	var dials atomic.Int32
	transport := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: f.trust, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		dials.Add(1)
		return new(net.Dialer).DialContext(ctx, network, address)
	}}
	defer transport.CloseIdleConnections()
	get := func(path string) *http.Response {
		r, _ := http.NewRequest(http.MethodGet, "https://"+f.listen+path, nil)
		r.Host = "example.test"
		response, err := transport.RoundTrip(r)
		if err != nil {
			t.Fatal(path, err)
		}
		if response.ProtoMajor != 2 || response.StatusCode != http.StatusOK {
			t.Fatal(path, response.Proto, response.StatusCode)
		}
		return response
	}
	stream := get("/events")
	defer stream.Body.Close()
	slow := get("/slow")
	defer slow.Body.Close()
	ended := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, stream.Body); ended <- err }()
	f.reconcile(1, f.spec(2, true, true))
	if isOpen(ended, 10*time.Second) {
		t.Fatal("the stream outlived its leaving backend")
	}
	next := get("/events")
	defer next.Body.Close()
	if got := next.Header.Get("X-Backend"); got != "new" {
		t.Fatal("the next stream went to", got)
	}
	close(f.slow)
	if body, err := io.ReadAll(slow.Body); err != nil || string(body) != "done" {
		t.Fatal("the request beside the stream did not finish:", string(body), err)
	}
	if n := dials.Load(); n != 1 {
		t.Fatal("the client connected", n, "times")
	}
	f.until("drained", func(o Observation) bool { return len(o.DrainedBackends) == 1 })
}
