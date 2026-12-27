// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// An app line of one gateway is not served on the other: the path answers 404
// there, also when a wider path of the host is served, and a slot whose lines
// name different gateways sends each gateway to its own entries.
func TestAnAppLineIsServedOnItsGatewayOnly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	gateway := func(id, ip string) (Gateway, string) {
		a := netip.AddrPortFrom(netip.MustParseAddr(ip), netip.MustParseAddrPort(sfcptest.Port(t)).Port())
		return Gateway{Enabled: true, Addresses: []netip.Addr{a.Addr()}, Ports: []uint16{a.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: id, Address: a.String()}}}, a.String()
	}
	external, externalAddress := gateway("web", "127.0.0.2")
	local, localAddress := gateway("web-local", "127.0.0.1")
	if err = m.ConfigureGateways(GatewayConfiguration{External: external, Local: local}, nil); err != nil {
		t.Fatal(err)
	}
	for _, app := range []string{"app", "inside"} {
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, app) }))
		defer backend.Close()
		spec := sharedTestSpec("team", app, "a.test", backend.URL)
		spec.Routes = nil
		spec.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
		if err = m.Reconcile(ctx, app, 1, 1, &spec); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if o, _ := m.Observe(app); o.Ready {
				break
			} else if time.Now().After(deadline) {
				t.Fatal("not healthy", o)
			}
		}
	}
	entry := func(id, app string) tree.Entry {
		return tree.Entry{ID: id, Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: app, Service: "web", Port: 8080}}
	}
	ports := []uint16{netip.MustParseAddrPort(externalAddress).Port(), netip.MustParseAddrPort(localAddress).Port()}
	at := func(path string) tree.Address {
		a, err := (tree.Address{Host: "a.test", Ports: ports, Path: path}).Normal()
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	slot := func(path string, entries ...tree.Entry) tree.Op {
		return treeOp(t, tree.OpSlotAdd, at(path).String(), tree.SlotValue{Kind: tree.SlotBalance, Entries: entries})
	}
	domain := treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{})
	full := treeApply(t, tree.Tree{}, domain, slot("/", entry("e", "app")), slot("/admin", entry("e", "app")), slot("/split", entry("e", "app"), entry("f", "inside")))
	id := func(path string) string { return tree.SlotID(at(path), false, "") }
	key := func(path, app, entry string) AppEntry { return AppEntry{"team", app, id(path), entry} }
	m.SetAppGateways(map[AppEntry]string{
		key("/", "app", "e"):         "external",
		key("/admin", "app", "e"):    "local",
		key("/split", "app", "e"):    "external",
		key("/split", "inside", "f"): "local",
	})
	m.SetTree(1, full, treeTestResolver)
	m.OpenTree()
	get := func(address, path string) (int, string) {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address+path, nil)
		req.Host = "a.test"
		response, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(raw)
	}
	expect := func(when, address, path string, status int, body string) {
		t.Helper()
		for range 4 {
			if code, got := get(address, path); code != status || body != "" && got != body {
				t.Fatal(when, address == externalAddress, path, code, got)
			}
		}
	}
	expect("lines", externalAddress, "/", 200, "app")
	expect("lines", localAddress, "/", 404, "")
	expect("lines", externalAddress, "/admin/x", 404, "")
	expect("lines", localAddress, "/admin/x", 200, "app")
	expect("lines", externalAddress, "/split", 200, "app")
	expect("lines", localAddress, "/split", 200, "inside")

	// A record that no longer names the lines does not open them.
	m.SetAppGateways(nil)
	expect("kept", externalAddress, "/admin/x", 404, "")
	expect("kept", localAddress, "/admin/x", 200, "app")

	// A line changed to the other gateway moves without a tree change.
	m.SetAppGateways(map[AppEntry]string{key("/admin", "app", "e"): "external"})
	expect("moved", externalAddress, "/admin/x", 200, "app")
	expect("moved", localAddress, "/admin/x", 404, "")

	// Entries no app line stands for are served on both.
	m.appGateways.Store(nil)
	expect("none", externalAddress, "/admin/x", 200, "app")
	expect("none", localAddress, "/admin/x", 200, "app")

	// An app.yaml's slot that no line names opens on local gateways only; a
	// slot made by hand on both.
	auto := full.Slots[id("/admin")]
	auto.Auto = &tree.Auto{By: "app/app"}
	full.Slots[id("/admin")] = auto
	m.SetTree(2, full, treeTestResolver)
	m.appGateways.Store(nil)
	m.SetAppGateways(map[AppEntry]string{})
	expect("unnamed", externalAddress, "/admin/x", 404, "")
	expect("unnamed", localAddress, "/admin/x", 200, "app")
	expect("by hand", externalAddress, "/", 200, "app")
	if len(m.unnamed) != 1 {
		t.Fatal(m.unnamed)
	}
	m.SetAppGateways(map[AppEntry]string{key("/admin", "app", "e"): "external"})
	expect("named again", externalAddress, "/admin/x", 200, "app")
	if len(m.unnamed) != 0 {
		t.Fatal(m.unnamed)
	}

	// A TLS name is known where any path of its host is served.
	m.SetAppGateways(map[AppEntry]string{key("/", "app", "e"): "local", key("/admin", "app", "e"): "external", key("/split", "app", "e"): "local", key("/split", "inside", "f"): "local"})
	rt := m.tree.Load()
	match := rt.view.Match("a.test", ports[0], "/")
	if !rt.hostOpen(m, match, "external") || !rt.hostOpen(m, match, "local") {
		t.Fatal("host with a path here is not known")
	}
	m.SetAppGateways(map[AppEntry]string{key("/admin", "app", "e"): "local"})
	if rt.hostOpen(m, match, "external") {
		t.Fatal("host of local lines only is known on the external gateway")
	}
}
