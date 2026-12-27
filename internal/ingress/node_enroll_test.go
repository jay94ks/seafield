// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestNodeEnrollOnlyOnHTTPS(t *testing.T) {
	var m Manager
	r := httptest.NewRequest("POST", "https://shop.example"+NodeEnrollPath+"enroll", nil)
	if _, ok := m.nodeEnroll(httptest.NewRequest("GET", "https://shop.example/.well-known/other", nil)); ok {
		t.Fatal("other path taken")
	}
	h, ok := m.nodeEnroll(r)
	w := httptest.NewRecorder()
	if h(w, r, netip.Addr{}); !ok || w.Code != 404 {
		t.Fatal("no handler must answer 404", w.Code)
	}
	called := false
	m.SetNodeEnroll(func(w http.ResponseWriter, _ *http.Request, src netip.Addr) { called = src.IsValid() })
	r.TLS = &tls.ConnectionState{}
	h, _ = m.nodeEnroll(r)
	h(httptest.NewRecorder(), r, netip.MustParseAddr("203.0.113.9"))
	if !called {
		t.Fatal("handler not called on HTTPS")
	}
	r.TLS = nil
	h, _ = m.nodeEnroll(r)
	called = false
	if h(httptest.NewRecorder(), r, netip.MustParseAddr("203.0.113.9")); called {
		t.Fatal("handler ran on plain HTTP")
	}
}

// The enrollment path is the node's own answer on every host the tree owns:
// whatever stands behind the host, or nothing at all.
func TestNodeEnrollAnswersWhateverIsBehindTheHost(t *testing.T) {
	m := &Manager{}
	app := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "gone", Service: "web", Port: 8080}}}}
	on := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "static.a.test:443/", tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200}}),
		treeOp(t, tree.OpSlotAdd, "redirect.a.test:443/", tree.SlotValue{Kind: tree.SlotRedirect, Redirect: &tree.Redirect{To: "https://a.test/"}}),
		treeOp(t, tree.OpSlotAdd, "noslot.a.test:443/only", app),
		treeOp(t, tree.OpSlotAdd, "down.a.test:443/", app),
		treeOp(t, tree.OpSlotAdd, "care.a.test:443/", app),
	)
	owner := tree.Owner{Kind: tree.OwnerApp, Tenant: "team", App: "gone"}
	for id, point := range on.Points {
		point.Owner = owner
		on.Points[id] = point
	}
	for id, slot := range on.Slots {
		if strings.HasPrefix(slot.Address.String(), "care.") {
			slot.Owner, slot.Auto = owner, &tree.Auto{By: "app/gone"}
			on.Slots[id] = slot
		}
	}
	on.Maintenance = map[string]tree.Maintenance{tree.MaintenanceKey("team", "gone"): {Static: &tree.Static{Status: 503}, Revision: 4}}
	m.SetTree(1, on, treeTestResolver)
	m.OpenTree()
	if err := m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	var source netip.Addr
	var tooBig bool
	m.SetNodeEnroll(func(w http.ResponseWriter, r *http.Request, src netip.Addr) {
		source = src
		_, err := io.ReadAll(r.Body)
		tooBig = err != nil
		w.WriteHeader(299)
	})
	g := &sharedGateway{manager: m, kind: "local", definition: Listener{ID: "web", Address: "10.0.0.1:443", TLS: true}, allowed: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}}
	ask := func(name string, edit func(*http.Request)) int {
		r := httptest.NewRequest("POST", "https://"+name+NodeEnrollPath+"enroll", strings.NewReader("x"))
		r.TLS = &tls.ConnectionState{ServerName: name}
		r.RemoteAddr = "203.0.113.9:4000"
		r.Header.Set("X-Forwarded-For", "198.51.100.1")
		if edit != nil {
			edit(r)
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code == 503 {
			t.Log(w.Body.String())
		}
		return w.Code
	}
	for _, name := range []string{"static.a.test", "redirect.a.test", "noslot.a.test", "down.a.test", "care.a.test"} {
		source = netip.Addr{}
		if code := ask(name, nil); code != 299 || source != netip.MustParseAddr("203.0.113.9") {
			t.Fatal(name, code, source, m.treeOpen.Load())
		}
	}
	other := func(r *http.Request) { r.URL.Path = "/page" }
	if code := ask("care.a.test", other); code != 503 {
		t.Fatal("not in maintenance", code)
	}
	source = netip.Addr{}
	if code := ask("static.a.test", func(r *http.Request) { r.TLS = nil }); code != 404 || source.IsValid() {
		t.Fatal("plain HTTP", code)
	}
	if code := ask("other.test", nil); code != 404 || source.IsValid() {
		t.Fatal("unknown host", code)
	}
	if code := ask("static.a.test", func(r *http.Request) { r.TLS.ServerName = "other.test" }); code != 421 {
		t.Fatal("another TLS authority", code)
	}
	if code := ask("static.a.test", func(r *http.Request) { r.Header.Set("X-Big", strings.Repeat("a", nodeEnrollHeaderBytes)) }); code != 431 {
		t.Fatal("header limit", code)
	}
	ask("static.a.test", func(r *http.Request) {
		r.Body = io.NopCloser(strings.NewReader(strings.Repeat("a", nodeEnrollBodyBytes+1)))
	})
	if !tooBig {
		t.Fatal("body limit")
	}
	now := uint64(time.Now().Unix())
	block := Block{ID: "host", Scope: "host", Host: "static.a.test", Node: "node-a", Response: "403", Actor: "admin", CreatedAt: now}
	if err := m.SetBlocks(2, "node-a", []Block{block}, now); err != nil {
		t.Fatal(err)
	}
	source = netip.Addr{}
	if code := ask("static.a.test", nil); code != 403 || source.IsValid() {
		t.Fatal("block", code)
	}
}
