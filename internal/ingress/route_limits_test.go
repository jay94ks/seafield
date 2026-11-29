// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRegistryBlobPathAndRouteLimitBounds(t *testing.T) {
	for path, want := range map[string]bool{
		"/v2/shop/web/blobs/uploads/":             true,
		"/v2/shop/web/blobs/uploads":              true,
		"/v2/shop/web/blobs/uploads/abc?x=1":      true,
		"/v2/web/blobs/sha256:0123abcd":           true,
		"/v2/web/manifests/latest":                false,
		"/v2/":                                    false,
		"/v2/_catalog":                            false,
		"/token":                                  false,
		"/v2/blobs/uploads/":                      false,
		"/v2/web/blobs/sha256:0123/extra":         false,
		"/v2/web/blobs/latest":                    false,
		"/other/web/blobs/sha256:0123abcd":        false,
		"/v2/a/blobs/b/blobs/sha256:0123abcd":     true,
		"/v2/shop/web/tags/list":                  false,
		"/v2/shop/web/blobs/uploads-not/whatever": false,
	} {
		if RegistryBlobPath(path) != want {
			t.Fatal(path, want)
		}
	}
	ok := RouteLimits{TimeoutMS: 6 * 3600 * 1000, IdleMS: 120000, ResponseMS: 60000, BodyBytes: 10 << 30, Requests: 4}
	if ok.Validate(4) != nil {
		t.Fatal("registry blob limits refused")
	}
	for _, bad := range []RouteLimits{
		{TimeoutMS: MaxRouteTimeoutMS + 1, IdleMS: 1000, ResponseMS: 1, BodyBytes: 1, Requests: 1},
		{TimeoutMS: 1, IdleMS: 0, ResponseMS: 1, BodyBytes: 1, Requests: 1},
		{TimeoutMS: 1, IdleMS: 1000, ResponseMS: MaxRouteResponseMS + 1, BodyBytes: 1, Requests: 1},
		{TimeoutMS: 1, IdleMS: 1000, ResponseMS: 1, BodyBytes: MaxRouteBodyBytes + 1, Requests: 1},
		{TimeoutMS: 1, IdleMS: 1000, ResponseMS: 1, BodyBytes: 1, Requests: 5},
		{TimeoutMS: 1, IdleMS: 1000, ResponseMS: 1001, BodyBytes: 1, Requests: 1},
	} {
		if bad.Validate(4) == nil {
			t.Fatal("limit over the cap accepted", bad)
		}
	}
	s := limitSpec(netip.MustParseAddrPort("127.0.0.1:1"), "127.0.0.1:2")
	s.Routes[0].Limits = nil
	s.Routes[0].BlobLimits = &ok
	raw, _ := json.Marshal(s)
	if _, err := DecodeSpec(string(raw)); err == nil {
		t.Fatal("blob limits without route limits accepted")
	}
}

func limitSpec(backend netip.AddrPort, listen string) Spec {
	limited := &RouteLimits{TimeoutMS: 5000, IdleMS: 1000, ResponseMS: 100, BodyBytes: 8, Requests: 1}
	blob := &RouteLimits{TimeoutMS: 5000, IdleMS: 3000, ResponseMS: 2000, BodyBytes: 64, Requests: 2}
	return Spec{Schema: 1, Owner: "owner", Listeners: []Listener{{ID: "clear", Address: listen}}, Routes: []Route{{ID: "limited", Host: "limited.test", Prefix: "/", Service: "api", Limits: limited, BlobLimits: blob}, {ID: "plain", Host: "plain.test", Prefix: "/", Service: "api"}}, Services: []Service{{ID: "api", Backends: []BackendSpec{{ID: "b", Task: "workload/task/a", Network: "net", Generation: 1, Address: backend.Addr(), Port: backend.Port(), Weight: 1, Capacity: 4, HealthPath: "/health"}}}}, MaxRequests: 4, MaxConnections: 16, MaxHeaderBytes: 4096, BufferBytes: 4 * 64 << 10, MaxBodyBytes: 32, RequestTimeoutMS: 5000, DialTimeoutMS: 100, ResponseHeaderTimeoutMS: 1000, HealthIntervalMS: 50}
}

func TestRouteLimitsCutSlowIdleLargeAndConcurrentRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	hold := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/slow-header", "/v2/web/blobs/sha256:00":
			time.Sleep(300 * time.Millisecond)
		case "/stall":
			w.WriteHeader(200)
			_, _ = io.WriteString(w, "a")
			http.NewResponseController(w).Flush()
			time.Sleep(1500 * time.Millisecond)
			_, _ = io.WriteString(w, "b")
			return
		case "/hold":
			<-hold
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer backend.Close()
	defer close(hold)
	listen := ingressPort(t)
	s := limitSpec(netip.MustParseAddrPort(strings.TrimPrefix(backend.URL, "http://")), listen)
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	key := "ingress/app/a"
	if err = m.Reconcile(ctx, key, 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	for {
		if o, e := m.Observe(key); e == nil && o.Ready {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("ingress not ready")
		case <-time.After(10 * time.Millisecond):
		}
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	do := func(host, path, body string) (int, string) {
		t.Helper()
		var reader io.Reader
		method := "GET"
		if body != "" {
			reader, method = strings.NewReader(body), "POST"
		}
		r, _ := http.NewRequestWithContext(ctx, method, "http://"+listen+path, reader)
		r.Host = host
		res, err := client.Do(r)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	// Response header: the route waits 100ms, the listener default 1s.
	if code, _ := do("limited.test", "/slow-header", ""); code != http.StatusGatewayTimeout {
		t.Fatal("route response limit not applied", code)
	}
	if code, body := do("plain.test", "/slow-header", ""); code != 200 || body != "ok" {
		t.Fatal("route without limits lost the listener default", code, body)
	}
	// Blob transfers use the blob budgets on the same route.
	if code, body := do("limited.test", "/v2/web/blobs/sha256:00", ""); code != 200 || body != "ok" {
		t.Fatal("blob path did not use the blob budget", code, body)
	}
	// Body: 8 bytes on the route, 64 on its blob transfers.
	if code, _ := do("limited.test", "/upload", "0123456789"); code != http.StatusRequestEntityTooLarge {
		t.Fatal("route body limit not applied", code)
	}
	if code, _ := do("limited.test", "/v2/web/blobs/uploads/x", "0123456789"); code != 200 {
		t.Fatal("blob body limit not applied", code)
	}
	// Idle: no byte for 1.5s against a 1s idle limit cuts the response.
	if _, body := do("limited.test", "/stall", ""); body == "ab" {
		t.Fatal("idle request not cut", body)
	}
	if code, body := do("plain.test", "/stall", ""); code != 200 || body != "ab" {
		t.Fatal("route without limits got an idle limit", code, body)
	}
	// Concurrent requests: one on the route at a time.
	done := make(chan int, 1)
	go func() { code, _ := do("limited.test", "/hold", ""); done <- code }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		i := m.instances[key]
		m.mu.Unlock()
		i.mu.Lock()
		held := i.routeRequests["limited"]
		i.mu.Unlock()
		if held == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("held request never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if code, _ := do("limited.test", "/", ""); code != http.StatusServiceUnavailable {
		t.Fatal("route request limit not applied", code)
	}
	if code, _ := do("plain.test", "/", ""); code != 200 {
		t.Fatal("another route shared the route's request limit", code)
	}
	hold <- struct{}{}
	if code := <-done; code != 200 {
		t.Fatal("held request", code)
	}
}
