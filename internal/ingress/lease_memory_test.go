// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Lab 2026-12-08 (x8app redeploys): each request wrote its lease and its
// return to the module DB, two synchronous commits under the instance lock,
// and on vps1 during a deploy's Raft burst every request took 1-2s. A lease
// lives in memory only: requests leave the stored record as it was, and a
// restart (which releases every pin anyway) still opens it.
func TestRequestLeasesDoNotWriteTheStore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") }))
	t.Cleanup(server.Close)
	spec := backendUpdateSpec()
	spec.Listeners[0].Address = ingressPort(t)
	spec.Services[0].Backends = spec.Services[0].Backends[:1]
	// One health round only within the test, so only requests could
	// change the stored record.
	spec.HealthIntervalMS = 30000
	address := netip.MustParseAddrPort(strings.TrimPrefix(server.URL, "http://"))
	spec.Services[0].Backends[0].Address, spec.Services[0].Backends[0].Port = address.Addr(), address.Port()
	path := filepath.Join(t.TempDir(), "ingress.db")
	deps := &backendTestDependencies{held: map[string]BackendSpec{}}
	m, err := Open(ctx, path, deps)
	if err != nil {
		t.Fatal(err)
	}
	const key = "listener"
	serveDirect(t, m, &spec)
	if err := m.Reconcile(ctx, key, 8, 7, &spec); err != nil {
		t.Fatal(err)
	}
	for {
		if o, err := m.Observe(key); err == nil && o.Ready && len(o.Backends) == 1 && len(o.DrainedBackends) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("backend never healthy")
		case <-time.After(10 * time.Millisecond):
		}
	}
	stored := func() string {
		rows, err := m.db.Scan("instance/" + key)
		if err != nil {
			t.Fatal(err)
		}
		return string(rows["instance/"+key])
	}
	before := stored()
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	for range 5 {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+spec.Listeners[0].Address+"/", nil)
		req.Host = "app.test"
		reply, err := client.Do(req)
		if err != nil || reply.StatusCode != http.StatusOK {
			t.Fatal("request", err, reply)
		}
		reply.Body.Close()
	}
	m.mu.Lock()
	i := m.instances[key]
	m.mu.Unlock()
	// The last return lands just after its reply.
	for {
		i.mu.Lock()
		ticket, active := i.record.Balances["web"].Ticket, i.requests()
		i.mu.Unlock()
		if ticket == 5 && active == 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("leases not kept in memory", ticket, active)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if after := stored(); after != before {
		t.Fatal("a request wrote the stored record")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m, err = Open(ctx, path, deps)
	if err != nil {
		t.Fatal("reopen", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}
