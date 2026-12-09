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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/errorpage"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

func treeOp(t *testing.T, op, address string, v any) tree.Op {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return tree.Op{Op: op, Address: address, Value: raw}
}

func treeApply(t *testing.T, tr tree.Tree, ops ...tree.Op) tree.Tree {
	t.Helper()
	r, err := tree.Apply(tr, tree.Actor{Owner: tree.Owner{Kind: tree.OwnerCluster}, Admin: true}, ops, 1)
	if err != nil {
		t.Fatal(err)
	}
	return r.Tree
}

func treeTestResolver(t tree.Target) (string, string, bool) { return t.Tenant, t.Name, true }

// The tree answers the (host, port) it knows: its slot sends a.test to
// app-b's Service although app-a's Spec routes a.test, static and redirect
// slots answer directly, the gate, holds and voted-off answer before any
// backend, and a host the tree does not know has no route.
func TestTreeRouterServesKnownHostsAndRefusesOthers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app-a "+r.URL.Path) }))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "app-b/1.0")
		io.WriteString(w, "app-b "+r.URL.Path)
	}))
	defer second.Close()
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	address := netip.MustParseAddrPort(sfcptest.Port(t))
	if err = m.ConfigureGateways(GatewayConfiguration{Local: Gateway{Enabled: true, Addresses: []netip.Addr{address.Addr()}, Ports: []uint16{address.Port()}, AllowedSources: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Listeners: []Listener{{ID: "web", Address: address.String()}}}}, nil); err != nil {
		t.Fatal(err)
	}
	if err = m.SetBlocks(1, "node-a", nil, uint64(time.Now().Unix())); err != nil {
		t.Fatal(err)
	}
	a := sharedTestSpec("team", "app-a", "a.test", first.URL)
	b := sharedTestSpec("team", "app-b", "b.test", second.URL)
	b.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	for key, s := range map[string]*Spec{"app-a": &a, "app-b": &b} {
		if err = m.Reconcile(ctx, key, 1, 1, s); err != nil {
			t.Fatal(err)
		}
	}
	wait := time.Now().Add(3 * time.Second)
	for {
		oa, _ := m.Observe("app-a")
		ob, _ := m.Observe("app-b")
		if oa.Ready && ob.Ready {
			break
		}
		if time.Now().After(wait) {
			t.Fatal("instances did not become healthy", oa, ob)
		}
		time.Sleep(10 * time.Millisecond)
	}
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	request := func(host, path string) (int, string, http.Header) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+address.String()+path, nil)
		req.Host = host
		response, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer response.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
		return response.StatusCode, string(raw), response.Header
	}
	port := strconv.Itoa(int(address.Port()))
	toB := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e-b", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}}
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/", toB),
		treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/robots.txt", tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200, ContentType: "text/plain", Body: []byte("User-agent: *")}}),
		treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/old/*", tree.SlotValue{Kind: tree.SlotRedirect, Redirect: &tree.Redirect{To: "https://new.test/{rest}", Status: 308, KeepQuery: true}}),
		treeOp(t, tree.OpSlotAdd, "a.test:"+port+"/gone", tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e-x", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "missing"}}}}),
	)
	root := tree.SlotID(mustAddress(t, "a.test:"+port+"/"), false, "")
	m.SetTree(3, tr, treeTestResolver)
	// Before the first open gate a request waits (tree_ready.go), then
	// gets 503 past the bound.
	treeReadyWait = 100 * time.Millisecond
	defer func() { treeReadyWait = 20 * time.Second }()
	if code, _, _ := request("a.test", "/x"); code != 503 {
		t.Fatal("tree host served before the gate opened", code)
	}
	if code, _, _ := request("b.test", "/"); code != 404 {
		t.Fatal("host outside the tree was served", code)
	}
	m.OpenTree()
	if code, body, h := request("a.test", "/x"); code != 200 || body != "app-b /x" || len(h.Values("Server")) != 1 || h.Get("Server") != ServerName {
		t.Fatal("tree slot did not route to its target", code, body, h.Values("Server"))
	}
	// Every ingress answer carries the watermark, its own pages too.
	if code, _, h := request("b.test", "/"); code != 404 || h.Get("Server") != ServerName {
		t.Fatal("ingress page without Server", code, h.Values("Server"))
	}
	// /.seafield/ is answered by ingress itself, never by the slot at /.
	if code, body, h := request("a.test", "/.seafield/img/404.webp"); code != 200 || h.Get("Content-Type") != "image/webp" || h.Get("ETag") == "" || strings.HasPrefix(body, "app-b") {
		t.Fatal("Seafield picture", code, h)
	}
	if code, body, _ := request("a.test", "/.seafield/nothing"); code != 404 || strings.HasPrefix(body, "app-b") {
		t.Fatal("unknown /.seafield/ path reached the app", code, body)
	}
	if tree.SeafieldPath+"/" != errorpage.Prefix {
		t.Fatal("tree and errorpage disagree on the Seafield path")
	}
	if code, body, h := request("a.test", "/robots.txt"); code != 200 || body != "User-agent: *" || h.Get("Content-Type") != "text/plain" {
		t.Fatal("static slot", code, body, h)
	}
	if code, _, h := request("a.test", "/old/p/q?x=1"); code != 308 || h.Get("Location") != "https://new.test/p/q?x=1" {
		t.Fatal("redirect slot", code, h.Get("Location"))
	}
	gone := tree.SlotID(mustAddress(t, "a.test:"+port+"/gone"), false, "")
	// An entry on for an app with no Spec here is an app between two
	// revisions: 503, not 404 (lab 2026-12-06, x8app redeploy).
	if code, _, _ := request("a.test", "/gone"); code != 503 {
		t.Fatal("no-target slot of an app answered", code)
	}
	if err = m.HoldSlot(SlotHold{Slot: root, Until: uint64(time.Now().Unix()) + 60, By: "kim", Reason: "check"}); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := request("a.test", "/x"); code != 503 {
		t.Fatal("held slot served", code)
	}
	states := map[string]SlotState{}
	for _, s := range m.TreeSlotStates() {
		states[s.Slot] = s
	}
	if states[root].State != "held" || states[root].Reason != "check" || states[gone].State != "no-target" {
		t.Fatal("slot states", states)
	}
	if err = m.ResumeSlot(root, ""); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := request("a.test", "/x"); code != 200 {
		t.Fatal("resumed slot still stopped", code)
	}
	// A voted-off mappable above stops the slot: 404 by default, and the
	// state names the mappable.
	off := treeApply(t, tr, treeOp(t, tree.OpEnable, "a.test", tree.EnableValue{Kind: tree.PointHost, On: false}))
	m.SetTree(4, off, treeTestResolver)
	if code, _, _ := request("a.test", "/x"); code != 404 {
		t.Fatal("voted-off host served", code)
	}
	states = map[string]SlotState{}
	for _, s := range m.TreeSlotStates() {
		states[s.Slot] = s
	}
	if states[root].State != "off" || states[root].Cause == "" {
		t.Fatal("inherited off", states[root])
	}
	// A hold survives a restart of the store.
	if err = m.HoldSlot(SlotHold{Slot: root, Entry: "e-b", Until: uint64(time.Now().Unix()) + 60, By: "kim"}); err != nil {
		t.Fatal(err)
	}
	if err = m.loadSlotHolds(); err != nil || len(m.SlotHolds()) != 1 {
		t.Fatal("hold not kept", err, m.SlotHolds())
	}
}

func mustAddress(t *testing.T, s string) tree.Address {
	t.Helper()
	a, err := tree.ParseAddress(s)
	if err != nil {
		t.Fatal(err)
	}
	a, err = a.Normal()
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSlotHoldRefusesBadExpiry(t *testing.T) {
	m, err := Open(context.Background(), filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	now := uint64(time.Now().Unix())
	for _, h := range []SlotHold{{Slot: "s-1", Until: now, By: "kim"}, {Slot: "s-1", Until: now + SlotHoldMax + 10, By: "kim"}, {Slot: "", Until: now + 10, By: "kim"}, {Slot: "s-1", Until: now + 10}} {
		if m.HoldSlot(h) == nil {
			t.Fatal("bad hold accepted", h)
		}
	}
	if err = m.HoldSlot(SlotHold{Slot: "s-1", Until: now + 2, By: "kim"}); err != nil || !m.slotHeld("s-1", "", now) {
		t.Fatal("hold", err)
	}
	if m.slotHeld("s-1", "", now+3) {
		t.Fatal("expired hold still stops")
	}
}
