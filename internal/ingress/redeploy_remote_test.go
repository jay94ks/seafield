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
	"testing"
	"time"
)

// lab r1-hotfix (x8-web, app revision 16→17): a gateway node whose slot sends
// to a backend on another node got a changed Spec at the same generation and
// stopped with "invalid or unmatched route/backend". The tree routes now, so
// a redeploy that moves the backend (and carries stale goal routes) keeps
// the gateway serving.
func TestSameGenerationRedeployToRemoteBackendKeepsServing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := func(body string) netip.AddrPort {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
		t.Cleanup(s.Close)
		return netip.MustParseAddrPort(strings.TrimPrefix(s.URL, "http://"))
	}
	local, remote := server("local"), server("remote")
	spec := Spec{Schema: 1, Owner: "owner", Tenant: "tenant", App: "x8", DynamicBackends: true, BindingRevision: 1, Listeners: []Listener{{ID: "clear", Address: ingressPort(t)}},
		Services:    []Service{{ID: "web", Backends: []BackendSpec{{ID: "web", Task: "workload/task/tenant/x8/web/a", Node: "node-a", Network: "net", Generation: 1, Revision: 1, Address: local.Addr(), Port: local.Port(), Weight: 1, Capacity: 2, HealthPath: "/"}}}},
		MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, BufferBytes: 128 << 10, MaxBodyBytes: 1024, RequestTimeoutMS: 2000, DialTimeoutMS: 200, ResponseHeaderTimeoutMS: 500, HealthIntervalMS: 50}
	spec.Routes = []Route{{ID: "root", Host: "x8.test", Prefix: "/", Service: "web"}}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), &backendTestDependencies{held: map[string]BackendSpec{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	const key = "ingress/app/tenant/x8/http"
	serveDirect(t, m, &spec)
	if err := m.Reconcile(ctx, key, 16, 1, &spec); err != nil {
		t.Fatal(err)
	}
	get := func() string {
		t.Helper()
		r, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+spec.Listeners[0].Address+"/", nil)
		r.Host = "x8.test"
		res, err := (&http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}).Do(r)
		if err != nil {
			t.Fatal("gateway closed", err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	waitFor := func(want string) {
		t.Helper()
		for get() != want {
			select {
			case <-ctx.Done():
				o, _ := m.Observe(key)
				t.Fatal("never served", want, o)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	waitFor("local")
	moved := spec
	moved.BindingRevision = 2
	moved.Services = []Service{{ID: "web", Backends: []BackendSpec{{ID: "web", Task: "workload/task/tenant/x8/web/b", Node: "node-b", Network: "net", Generation: 2, Revision: 2, Address: remote.Addr(), Port: remote.Port(), Weight: 1, Capacity: 2, HealthPath: "/"}}}}
	// Stale goal routes are not read any more, even when they name nothing.
	moved.Routes = []Route{{ID: "root", Host: "x8.test", Prefix: "/", Service: "gone"}}
	if err := m.Reconcile(ctx, key, 17, 1, &moved); err != nil {
		t.Fatal("same-generation redeploy refused", err)
	}
	waitFor("remote")
	if o, err := m.Observe(key); err != nil || o.Error != "" || o.Generation != 1 || o.Revision != 17 {
		t.Fatal("gateway failed after redeploy", o, err)
	}
}

// lab r1-hotfix (x8-web2): the first deploy of a new app whose backend runs on
// another node than the gateway node (vps1 external :80, backend on jay3)
// also stopped the gateway. The tree routes now: the new app's Spec, with
// stale goal routes and listeners, joins the backend pools while :80 keeps
// serving the app already there, and the new host reaches the remote
// backend.
func TestFirstDeployToRemoteBackendKeepsServing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	server := func(body string) netip.AddrPort {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
		t.Cleanup(s.Close)
		return netip.MustParseAddrPort(strings.TrimPrefix(s.URL, "http://"))
	}
	local, remote := server("local"), server("remote")
	address := ingressPort(t)
	base := Spec{Schema: 1, Owner: "owner", Tenant: "tenant", DynamicBackends: true, BindingRevision: 1, Listeners: []Listener{{ID: "clear", Address: address}},
		MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, BufferBytes: 128 << 10, MaxBodyBytes: 1024, RequestTimeoutMS: 2000, DialTimeoutMS: 200, ResponseHeaderTimeoutMS: 500, HealthIntervalMS: 50}
	first := base
	first.App = "x8"
	first.Services = []Service{{ID: "web", Backends: []BackendSpec{{ID: "web", Task: "workload/task/tenant/x8/web/a", Node: "node-a", Network: "net", Generation: 1, Revision: 1, Address: local.Addr(), Port: local.Port(), Weight: 1, Capacity: 2, HealthPath: "/"}}}}
	first.Routes = []Route{{ID: "root", Host: "x8.test", Prefix: "/", Service: "web"}}
	second := base
	second.App = "x8-web2"
	second.Services = []Service{{ID: "web", Backends: []BackendSpec{{ID: "web", Task: "workload/task/tenant/x8-web2/web/a", Node: "node-b", Network: "net", Generation: 1, Revision: 1, Address: remote.Addr(), Port: remote.Port(), Weight: 1, Capacity: 2, HealthPath: "/"}}}}
	second.Routes = []Route{{ID: "root", Host: "web2.test", Prefix: "/", Service: "web"}}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), &backendTestDependencies{held: map[string]BackendSpec{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	// The tree already sends both hosts (x-sfc.ingress lines are Auto slots
	// before the app's first instance exists).
	serveDirect(t, m, &first, &second)
	if err := m.Reconcile(ctx, "ingress/app/tenant/x8/http", 16, 1, &first); err != nil {
		t.Fatal(err)
	}
	get := func(host string) (string, error) {
		r, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/", nil)
		r.Host = host
		res, err := (&http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}).Do(r)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b), nil
	}
	waitFor := func(host, want string) {
		t.Helper()
		for {
			got, err := get(host)
			if err != nil {
				t.Fatal(":80 closed", err)
			}
			if got == want {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("never served", host, want, got)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	waitFor("x8.test", "local")
	const key = "ingress/app/tenant/x8-web2/http"
	if err := m.Reconcile(ctx, key, 17, 1, &second); err != nil {
		t.Fatal("first deploy refused", err)
	}
	waitFor("web2.test", "remote")
	waitFor("x8.test", "local")
	if o, err := m.Observe(key); err != nil || o.Error != "" || o.Generation != 1 || o.Revision != 17 {
		t.Fatal("new app failed on the gateway", o, err)
	}
}
