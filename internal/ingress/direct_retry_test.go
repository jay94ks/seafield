// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// startPair serves a service with the backends at first and second.
func startPair(t *testing.T, ctx context.Context, first, second string) netip.AddrPort {
	t.Helper()
	healthRecheck = time.Minute
	t.Cleanup(func() { healthRecheck = 0 })
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), &grantDeps{boundaryDependencies: boundaryDependencies{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	const key = "grant/app-g#1.0"
	s := sharedTestSpec("team", key, "g.test", first)
	s.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	other := sharedTestSpec("team", key, "g.test", second).Services[0].Backends[0]
	other.ID, other.Task = "w2", "task/w2"
	s.Services[0].Backends = append(s.Services[0].Backends, other)
	if err = m.Reconcile(ctx, key, 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	host := "g.test:" + strings.Split(address.String(), ":")[1]
	entries := []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: key, Service: "web", Port: 8080}}}
	m.SetTree(2, treeApply(t, tree.Tree{}, treeOp(t, tree.OpDomainAdd, "g.test", tree.DomainValue{}), treeOp(t, tree.OpSlotAdd, host+"/", tree.SlotValue{Kind: tree.SlotBalance, Entries: entries})), treeTestResolver)
	m.OpenTree()
	time.Sleep(300 * time.Millisecond)
	return address
}

func send(t *testing.T, ctx context.Context, address netip.AddrPort, method, body string) (int, string) {
	t.Helper()
	var sent io.Reader
	if body != "" {
		sent = strings.NewReader(body)
	}
	req, _ := http.NewRequestWithContext(ctx, method, "http://"+address.String()+"/", sent)
	req.Host = "g.test"
	response, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(raw)
}

func echo(name string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		io.WriteString(w, name+string(raw))
	}))
}

// A backend that stops taking connections fails no request while another one
// serves: each request that did not reach it goes to the other, body and all.
func TestUnreachedBackendFailsNoRequest(t *testing.T) {
	for _, method := range []string{"GET", "POST"} {
		t.Run(method, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stays, goes := echo("stays"), echo("goes")
			defer stays.Close()
			address := startPair(t, ctx, stays.URL, goes.URL)
			goes.Close()
			body := ""
			if method == "POST" {
				body = "-body"
			}
			for range 20 {
				if status, got := send(t, ctx, address, method, body); status != 200 || got != "stays"+body {
					t.Fatalf("%d %q", status, got)
				}
			}
		})
	}
}

// With no other backend the request fails as before.
func TestUnreachedOnlyBackendAnswersUnavailable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, b := echo("a"), echo("b")
	address := startPair(t, ctx, a.URL, b.URL)
	a.Close()
	b.Close()
	if status, _ := send(t, ctx, address, "POST", "-body"); status != 503 && status != 502 {
		t.Fatal(status)
	}
}

// A connection that breaks after the backend took the request is not sent
// again: the backend may have acted on it.
func TestBrokenConnectionIsNotSentAgain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	seen := map[string]int{}
	handler := func(cut bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			if len(raw) == 0 {
				return
			}
			mu.Lock()
			seen[string(raw)]++
			mu.Unlock()
			if cut {
				c, _, _ := w.(http.Hijacker).Hijack()
				c.Close()
			}
		}
	}
	stays, cuts := httptest.NewServer(handler(false)), httptest.NewServer(handler(true))
	defer stays.Close()
	defer cuts.Close()
	address := startPair(t, ctx, stays.URL, cuts.URL)
	failed := 0
	for n := range 6 {
		if status, _ := send(t, ctx, address, "POST", strings.Repeat("x", n+1)); status != 200 {
			failed++
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if failed == 0 {
		t.Fatal("the cutting backend was never tried")
	}
	for body, n := range seen {
		if n != 1 {
			t.Fatalf("%q reached a backend %d times", body, n)
		}
	}
}
