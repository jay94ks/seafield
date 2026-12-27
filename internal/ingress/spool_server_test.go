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

// A client that takes nothing of an event stream or an upgraded connection
// fills that connection's disk share and no more, and whichever limit ends the
// request ends the client connection and gives the share back.
func TestStalledRealtimeClientIsSpooledThenCut(t *testing.T) {
	for name, c := range map[string]struct {
		limits  *RouteLimits
		timeout int
	}{
		"idle limit":         {&RouteLimits{TimeoutMS: 30_000, IdleMS: 1500, ResponseMS: 1000, BodyBytes: 1024, Requests: 4}, 5000},
		"route time limit":   {&RouteLimits{TimeoutMS: 1500, IdleMS: 30_000, ResponseMS: 1000, BodyBytes: 1024, Requests: 4}, 5000},
		"no limits on route": {nil, 1500},
	} {
		t.Run(name, func(t *testing.T) { stalledRealtimeClient(t, c.limits, c.timeout) })
	}
}

func stalledRealtimeClient(t *testing.T, limits *RouteLimits, timeout int) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const total = 32 << 20
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := make([]byte, 32<<10)
		switch r.URL.Path {
		case "/events":
			w.Header().Set("Content-Type", "text/event-stream")
			for range total / len(chunk) {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
			<-r.Context().Done()
		case "/socket":
			c, buffered, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer c.Close()
			_, _ = buffered.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: test\r\n\r\n")
			if buffered.Flush() != nil {
				return
			}
			for range total / len(chunk) {
				if _, err := c.Write(chunk); err != nil {
					return
				}
			}
			_, _ = io.Copy(io.Discard, buffered)
		}
	}))
	defer backend.Close()
	addr := netip.MustParseAddrPort(strings.TrimPrefix(backend.URL, "http://"))
	listen := ingressPort(t)
	s := Spec{Schema: 1, Owner: "owner", Listeners: []Listener{{ID: "http", Address: listen}}, Routes: []Route{{ID: "r", Host: "app.test", Prefix: "/", Service: "api", Limits: limits}}, Services: []Service{{ID: "api", Backends: []BackendSpec{{ID: "a", Task: "workload/task/a", Network: "net", Generation: 1, Address: addr.Addr(), Port: addr.Port(), Weight: 1, Capacity: 4, HealthPath: "/health"}}}}, MaxRequests: 4, MaxConnections: 8, MaxHeaderBytes: 1024, BufferBytes: 1 << 20, MaxBodyBytes: 1024, RequestTimeoutMS: timeout, DialTimeoutMS: 100, ResponseHeaderTimeoutMS: 500, HealthIntervalMS: 50}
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
		time.Sleep(20 * time.Millisecond)
	}
	for path, extra := range map[string]string{"/events": "", "/socket": "Connection: Upgrade\r\nUpgrade: test\r\n"} {
		c, err := net.Dial("tcp", listen)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		if _, err = io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: app.test\r\n"+extra+"\r\n"); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(c)
		if _, err = r.ReadString('\n'); err != nil {
			t.Fatal(path, err)
		}
		// Nothing more is read until the connection is over.
		most := int64(0)
		for deadline := time.Now().Add(10 * time.Second); ; {
			used := m.spool.used.Load()
			most = max(most, used)
			if most > 0 && used == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: not cut; used %d, most %d", path, used, most)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if most != DefaultRealtimeConnectionDiskKiB<<10 {
			t.Fatalf("%s: used at most %d", path, most)
		}
		got, err := io.Copy(io.Discard, r)
		if isTimeout(err) || got >= total {
			t.Fatalf("%s: the client connection stayed open: %d bytes, %v", path, got, err)
		}
		m.mu.Lock()
		i := m.instances[key]
		m.mu.Unlock()
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			i.mu.Lock()
			open := i.realtime
			i.mu.Unlock()
			if open == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the handler did not end", path)
			}
		}
	}
}
