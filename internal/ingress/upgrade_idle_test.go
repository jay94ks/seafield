// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An upgraded connection is idle only when no byte moves either way: traffic
// in one direction keeps it past the limit, and a silent one is cut at the
// limit and logged once with the reason.
func TestUpgradedConnectionIdleLimit(t *testing.T) {
	log := &lockedLog{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	defer slog.SetDefault(previous)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		c, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = buffered.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: test\r\n\r\n")
		if buffered.Flush() != nil {
			return
		}
		if r.URL.Path == "/push" {
			go func() {
				for range time.Tick(300 * time.Millisecond) {
					if _, err := c.Write([]byte("x")); err != nil {
						return
					}
				}
			}()
		}
		_, _ = io.Copy(io.Discard, buffered)
	}))
	defer backend.Close()
	addr := netip.MustParseAddrPort(strings.TrimPrefix(backend.URL, "http://"))
	listen := ingressPort(t)
	limits := &RouteLimits{TimeoutMS: 30_000, IdleMS: 1000, ResponseMS: 1000, BodyBytes: 1024, Requests: 4}
	s := Spec{Schema: 1, Owner: "owner", Listeners: []Listener{{ID: "http", Address: listen}}, Routes: []Route{{ID: "r", Host: "app.test", Prefix: "/", Service: "api", Limits: limits}}, Services: []Service{{ID: "api", Backends: []BackendSpec{{ID: "a", Task: "workload/task/a", Network: "net", Generation: 1, Address: addr.Addr(), Port: addr.Port(), Weight: 1, Capacity: 4, HealthPath: "/health"}}}}, MaxRequests: 4, MaxConnections: 8, MaxHeaderBytes: 1024, BufferBytes: 1 << 20, MaxBodyBytes: 1024, RequestTimeoutMS: 5000, DialTimeoutMS: 100, ResponseHeaderTimeoutMS: 500, HealthIntervalMS: 50}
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
	upgrade := func(path string) (net.Conn, *bufio.Reader) {
		c, err := net.Dial("tcp", listen)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		if _, err = io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: app.test\r\nConnection: Upgrade\r\nUpgrade: test\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(c)
		response, err := http.ReadResponse(r, nil)
		if err != nil || response.StatusCode != http.StatusSwitchingProtocols {
			t.Fatal("no upgrade", err, response)
		}
		return c, r
	}

	// Backend to client only, for three times the limit.
	c, r := upgrade("/push")
	for start := time.Now(); time.Since(start) < 3*time.Second; {
		if _, err := r.ReadByte(); err != nil {
			t.Fatalf("a busy connection was cut after %v: %v", time.Since(start), err)
		}
	}
	c.Close()
	// Client to backend only.
	c, r = upgrade("/quiet")
	for range 10 {
		time.Sleep(300 * time.Millisecond)
		if _, err := c.Write([]byte("y")); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := r.ReadByte(); !isTimeout(err) {
		t.Fatal("a connection the client keeps writing to was cut", err)
	}
	c.Close()
	time.Sleep(200 * time.Millisecond)
	if lines := log.cuts(); len(lines) != 0 {
		t.Fatal("a connection the client closed was logged as cut", lines)
	}

	// Silent.
	c, r = upgrade("/quiet")
	start := time.Now()
	if _, err := r.ReadByte(); err == nil || isTimeout(err) {
		t.Fatal("a silent connection was not cut", err)
	}
	if took := time.Since(start); took < 900*time.Millisecond || took > 3*time.Second {
		t.Fatal("cut after", took)
	}
	for deadline := time.Now().Add(3 * time.Second); len(log.cuts()) == 0 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	if lines := log.cuts(); len(lines) != 1 || !strings.Contains(lines[0], "response-idle") {
		t.Fatal("cut log", lines)
	}
}

func isTimeout(err error) bool {
	e, ok := err.(net.Error)
	return ok && e.Timeout()
}
