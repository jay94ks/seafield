// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Open event streams and upgraded connections take no request slot, backend
// capacity or connection slot, so an ordinary request is served beside as many
// of them as the limits allow; one more than that is refused.
func TestRealtimeLeavesRequestSlots(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: 1\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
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
	defer backend.Close()
	addr := netip.MustParseAddrPort(strings.TrimPrefix(backend.URL, "http://"))
	listen := ingressPort(t)
	limits := &RouteLimits{TimeoutMS: 30_000, IdleMS: 30_000, ResponseMS: 1000, BodyBytes: 1024, Requests: 2}
	// Every ordinary limit is 2: one stream and one socket would fill them.
	s := Spec{Schema: 1, Owner: "owner", Listeners: []Listener{{ID: "http", Address: listen}}, Routes: []Route{{ID: "r", Host: "app.test", Prefix: "/", Service: "api", Limits: limits}}, Services: []Service{{ID: "api", Backends: []BackendSpec{{ID: "a", Task: "workload/task/a", Network: "net", Generation: 1, Address: addr.Addr(), Port: addr.Port(), Weight: 1, Capacity: 2, HealthPath: "/health"}}}}, MaxRequests: 2, MaxConnections: 2, MaxHeaderBytes: 1024, BufferBytes: 1 << 20, MaxBodyBytes: 1024, RequestTimeoutMS: 5000, DialTimeoutMS: 100, ResponseHeaderTimeoutMS: 500, HealthIntervalMS: 50}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := m.SetLimits(Limits{QueueLength: -1}); err != nil {
		t.Fatal(err)
	}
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
		time.Sleep(20 * time.Millisecond)
	}
	open := func(path, extra string) (net.Conn, *http.Response) {
		c, err := net.Dial("tcp", listen)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		if _, err = io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: app.test\r\n"+extra+"\r\n"); err != nil {
			t.Fatal(err)
		}
		response, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(path, err)
		}
		return c, response
	}
	ordinary := func() int {
		c, response := open("/plain", "")
		_, _ = io.Copy(io.Discard, response.Body)
		c.Close()
		time.Sleep(50 * time.Millisecond)
		return response.StatusCode
	}

	stream, response := open("/events", "")
	if response.StatusCode != 200 {
		t.Fatal("stream", response.StatusCode)
	}
	_, response = open("/socket", "Connection: Upgrade\r\nUpgrade: test\r\n")
	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatal("socket", response.StatusCode)
	}
	for range 3 {
		if status := ordinary(); status != 200 {
			t.Fatal("ordinary request beside realtime connections:", status)
		}
	}
	// The route allows 2 realtime connections; both are taken.
	_, response = open("/events", "")
	if response.StatusCode != 503 || response.Header.Get("Retry-After") == "" {
		t.Fatal("third realtime connection", response.StatusCode, response.Header)
	}
	stream.Close()
	for deadline := time.Now().Add(3 * time.Second); ; {
		_, response = open("/events", "")
		if response.StatusCode == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a closed stream kept its slot", response.StatusCode)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestRealtimeMemoryLimit(t *testing.T) {
	m := &Manager{}
	if got := m.maxRealtime(); got != 512 {
		t.Fatal("default realtime connections", got)
	}
	if err := m.SetLimits(Limits{RealtimeMemoryMiB: 1}); err != nil {
		t.Fatal(err)
	}
	if got := m.maxRealtime(); got != 8 {
		t.Fatal("realtime connections in 1 MiB", got)
	}
	for _, bad := range []int{-1, maxRealtimeMemoryMiB + 1} {
		if m.SetLimits(Limits{RealtimeMemoryMiB: bad}) == nil {
			t.Fatal("accepted", bad)
		}
	}
}
