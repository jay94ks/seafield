// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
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
)

// limitsHarness serves one ingress whose backend holds "/slow" until released,
// with MaxRequests 1 in the Spec and the node's limits as given.
func limitsHarness(t *testing.T, node Limits) (do func(path string) (int, string, error), entered chan struct{}, release func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	entered = make(chan struct{}, 16)
	gate := make(chan struct{})
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			entered <- struct{}{}
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, "ok")
	}))
	t.Cleanup(a.Close)
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	if err = m.SetLimits(node); err != nil {
		t.Fatal(err)
	}
	address := netip.MustParseAddrPort(ingressPort(t))
	configuration := GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}
	if err = m.ConfigureGateways(configuration, nil); err != nil {
		t.Fatal(err)
	}
	spec := sharedTestSpec("tenant", "app", "tenant.test", a.URL)
	spec.MaxRequests = 1
	spec.Services[0].Backends[0].Capacity = 1
	spec.BufferBytes = 64 << 10
	spec.RequestTimeoutMS = 10000
	spec.ResponseHeaderTimeoutMS = 10000
	routeSpecsViaTree(t, m, []uint16{address.Port()}, spec)
	if err = m.Reconcile(ctx, "app", 1, 1, &spec); err != nil {
		t.Fatal(err)
	}
	for {
		o, _ := m.Observe("app")
		if o.Ready {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("readiness", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	do = func(path string) (int, string, error) {
		q, e := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+path, nil)
		if e != nil {
			return 0, "", e
		}
		q.Host = "tenant.test"
		reply, e := client.Do(q)
		if e != nil {
			return 0, "", e
		}
		defer reply.Body.Close()
		raw, e := io.ReadAll(reply.Body)
		return reply.StatusCode, string(raw) + "|" + reply.Header.Get("Retry-After"), e
	}
	return do, entered, func() { close(gate) }
}

func TestRequestWaitsForASlotInsteadOfBeingRefused(t *testing.T) {
	do, entered, release := limitsHarness(t, Limits{})
	first := make(chan int, 1)
	go func() { c, _, _ := do("/slow"); first <- c }()
	<-entered
	second := make(chan [2]any, 1)
	go func() { c, b, _ := do("/fast"); second <- [2]any{c, b} }()
	select {
	case got := <-second:
		t.Fatalf("the second request did not wait for the slot: %v", got)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	got := <-second
	if got[0] != 200 {
		t.Fatalf("the queued request got %v", got)
	}
	if c := <-first; c != 200 {
		t.Fatal("first", c)
	}
}

func TestFullQueueAndWaitTimeoutAnswer503WithRetryAfter(t *testing.T) {
	do, entered, release := limitsHarness(t, Limits{QueueLength: 1, QueueWait: 600 * time.Millisecond})
	defer release()
	go func() { do("/slow") }()
	<-entered
	waiting := make(chan [2]any, 1)
	go func() { c, b, _ := do("/fast"); waiting <- [2]any{c, b} }()
	time.Sleep(150 * time.Millisecond)
	// The queue holds one waiter: this one is refused at once.
	start := time.Now()
	code, body, err := do("/fast")
	if err != nil || code != 503 || body[len(body)-2:] != "|5" {
		t.Fatalf("queue full: %d %q %v", code, body, err)
	}
	if time.Since(start) > 400*time.Millisecond {
		t.Fatal("a full queue answered slowly")
	}
	// The waiter gives up after queueWait.
	got := <-waiting
	if got[0] != 503 {
		t.Fatalf("the waiter after its wait: %v", got)
	}
}

func TestNodeLimitsLowerTheSpec(t *testing.T) {
	if effective(64, 0) != 64 || effective(64, 8) != 8 || effective(4, 8) != 4 {
		t.Fatal("effective is the smaller of the Spec and the node")
	}
	if (Limits{QueueLength: -2}).Validate() == nil || (Limits{MaxRequests: 5000}).Validate() == nil {
		t.Fatal("bad limits accepted")
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The refusing state logs once when it starts and once when requests are
// served again; the next refusal logs again.
func TestRefusingStateLogsEnterAndExit(t *testing.T) {
	var buf lockedBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(previous)
	do, entered, release := limitsHarness(t, Limits{QueueLength: -1})
	go func() { do("/slow") }()
	<-entered
	for range 3 {
		if code, _, _ := do("/fast"); code != 503 {
			t.Fatal("not refused", code)
		}
	}
	release()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if code, _, _ := do("/fast"); code == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never served again")
		}
		time.Sleep(20 * time.Millisecond)
	}
	lines := strings.Split(buf.String(), "\n")
	var enter, exit int
	for _, l := range lines {
		if strings.Contains(l, "refuses requests") {
			enter++
		}
		if strings.Contains(l, "accepts requests again") {
			exit++
		}
	}
	if enter != 1 || exit != 1 {
		t.Fatalf("enter %d exit %d in %q", enter, exit, lines)
	}
}
