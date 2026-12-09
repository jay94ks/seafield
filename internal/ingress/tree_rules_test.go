// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

type treeRig struct {
	t       *testing.T
	ctx     context.Context
	m       *Manager
	address netip.AddrPort
	port    string
	client  *http.Client
}

// newTreeRig starts one app (team/app-b, service web:8080) behind a shared
// gateway; backend answers what it is given.
func newTreeRig(t *testing.T, backend http.HandlerFunc) *treeRig {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server := httptest.NewServer(backend)
	t.Cleanup(server.Close)
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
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
	b := sharedTestSpec("team", "app-b", "b.test", server.URL)
	b.Services[0].Source = &ServiceSource{Service: "web", Port: 8080}
	b.Services[0].Backends[0].HealthPath = "/health"
	if err = m.Reconcile(ctx, "app-b", 1, 1, &b); err != nil {
		t.Fatal(err)
	}
	wait := time.Now().Add(3 * time.Second)
	for o, _ := m.Observe("app-b"); !o.Ready; o, _ = m.Observe("app-b") {
		if time.Now().After(wait) {
			t.Fatal("instance did not become healthy", o)
		}
		time.Sleep(10 * time.Millisecond)
	}
	client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(client.CloseIdleConnections)
	return &treeRig{t: t, ctx: ctx, m: m, address: address, port: strconv.Itoa(int(address.Port())), client: client}
}

func (g *treeRig) get(host, path, accept string) (int, string, http.Header) {
	g.t.Helper()
	req, _ := http.NewRequestWithContext(g.ctx, "GET", "http://"+g.address.String()+path, nil)
	req.Host = host
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	response, err := g.client.Do(req)
	if err != nil {
		g.t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(response.Body, 8192))
	return response.StatusCode, string(raw), response.Header
}

// Error rules: a 5xx from the app is replaced before a byte leaves, by the
// type branch for its Content-Type or the rule's own slot; a rule on the
// host covers a slot with no target; the replacing slot answers once.
func TestTreeErrorRulesReplaceFailedAnswers(t *testing.T) {
	g := newTreeRig(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
		case "/api":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(503)
			io.WriteString(w, `{"secret":"app"}`)
		case "/page":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(500)
			io.WriteString(w, "<p>stack trace</p>")
		case "/teapot":
			w.WriteHeader(418)
		default:
			io.WriteString(w, "ok "+r.URL.Path)
		}
	})
	host := "a.test:" + g.port
	toB := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e-b", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}}
	jsonReply := tree.SlotValue{Kind: tree.SlotStatic, Internal: true, Name: "json", Static: &tree.Static{Status: 503, ContentType: "application/json", Body: []byte(`{"error":"maintenance"}`)}}
	page := tree.SlotValue{Kind: tree.SlotStatic, Internal: true, Name: "page", Static: &tree.Static{Status: 503, ContentType: "text/html", Body: []byte("<h1>점검 중</h1>")}}
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, host+"/", toB),
		treeOp(t, tree.OpSlotAdd, host+"/down", tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e-x", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "missing"}}}}),
		treeOp(t, tree.OpSlotAdd, "a.test", jsonReply),
		treeOp(t, tree.OpSlotAdd, "a.test", page),
	)
	jsonID := tree.SlotID(tree.Address{Host: "a.test"}, true, "json")
	pageID := tree.SlotID(tree.Address{Host: "a.test"}, true, "page")
	if _, ok := tr.Slots[jsonID]; !ok {
		t.Fatal("internal slot id", tr.Slots)
	}
	tr = treeApply(t, tr,
		treeOp(t, tree.OpErrorAdd, host+"/", tree.ErrorValue{Rule: tree.ErrorRule{Match: []string{"5xx"}, To: pageID, Types: []tree.TypeRule{{Media: "application/*json", To: jsonID}}}}),
		treeOp(t, tree.OpErrorAdd, "a.test", tree.ErrorValue{Kind: tree.PointHost, Rule: tree.ErrorRule{Match: []string{"no-target"}, To: pageID}}),
	)
	g.m.SetTree(2, tr, treeTestResolver)
	g.m.OpenTree()
	if code, body, _ := g.get("a.test", "/x", ""); code != 200 || body != "ok /x" {
		t.Fatal("plain answer", code, body)
	}
	if code, body, h := g.get("a.test", "/api", ""); code != 503 || body != `{"error":"maintenance"}` || h.Get("Content-Type") != "application/json" {
		t.Fatal("json branch", code, body, h)
	}
	if code, body, _ := g.get("a.test", "/page", ""); code != 503 || !strings.Contains(body, "점검") || strings.Contains(body, "stack") {
		t.Fatal("rule target", code, body)
	}
	if code, _, _ := g.get("a.test", "/teapot", ""); code != 418 {
		t.Fatal("unmatched status replaced", code)
	}
	if code, body, _ := g.get("a.test", "/down", "text/html"); code != 503 || !strings.Contains(body, "점검") {
		t.Fatal("host rule for no-target", code, body)
	}
}

// "@seafield" answers a matched rule with the Seafield page; "오류 정보
// 노출 최소화" on the host:port does the same for every app 4xx/5xx and
// keeps the status, while 2xx/3xx pass and a matching rule still wins.
func TestTreeSeafieldErrorPages(t *testing.T) {
	g := newTreeRig(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
		case "/page":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(500)
			io.WriteString(w, "<p>stack trace</p>")
		case "/api":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Debug", "app")
			w.WriteHeader(503)
			io.WriteString(w, `{"secret":"app"}`)
		case "/teapot":
			w.WriteHeader(418)
			io.WriteString(w, "teapot body")
		case "/moved":
			http.Redirect(w, r, "/x", http.StatusFound)
		case "/login":
			w.Header().Set("WWW-Authenticate", `Basic realm="app"`)
			w.Header().Set("X-Debug", "app")
			w.WriteHeader(401)
			io.WriteString(w, "who are you")
		default:
			io.WriteString(w, "ok "+r.URL.Path)
		}
	})
	host := "a.test:" + g.port
	toB := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e-b", Target: tree.Target{Kind: tree.TargetApp, Tenant: "team", Name: "app-b", Service: "web", Port: 8080}}}}
	page := tree.SlotValue{Kind: tree.SlotStatic, Internal: true, Name: "page", Static: &tree.Static{Status: 503, ContentType: "text/html", Body: []byte("<h1>점검 중</h1>")}}
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, host+"/", toB),
		treeOp(t, tree.OpSlotAdd, "a.test", page),
		treeOp(t, tree.OpErrorAdd, host+"/", tree.ErrorValue{Rule: tree.ErrorRule{Match: []string{"418"}, To: tree.ErrorTargetSeafield}}),
	)
	g.m.SetTree(2, tr, treeTestResolver)
	g.m.OpenTree()
	if code, _, h := g.get("a.test", "/login", ""); code != 401 || h.Get("WWW-Authenticate") != `Basic realm="app"` {
		t.Fatal("app 401 while off", code, h)
	}
	if code, body, _ := g.get("a.test", "/teapot", ""); code != 418 || strings.Contains(body, "teapot body") || !strings.Contains(body, http.StatusText(418)) {
		t.Fatal("@seafield target", code, body)
	}
	if code, body, _ := g.get("a.test", "/page", "text/html"); code != 500 || !strings.Contains(body, "stack trace") {
		t.Fatal("app body replaced while the toggle is off", code, body)
	}
	tr = treeApply(t, tr, treeOp(t, tree.OpMinimalErrors, host, tree.MinimalErrorsValue{On: true}))
	for _, p := range tr.Points {
		if p.Kind == tree.PointPort && (!p.MinimalErrors || p.Pinned) {
			t.Fatal("toggle point", p)
		}
	}
	g.m.SetTree(3, tr, treeTestResolver)
	if code, body, _ := g.get("a.test", "/page", "text/html"); code != 500 || strings.Contains(body, "stack trace") || !strings.Contains(body, "<!doctype html>") {
		t.Fatal("minimal errors, html", code, body)
	}
	if code, body, h := g.get("a.test", "/api", ""); code != 503 || strings.Contains(body, "secret") || h.Get("X-Debug") != "" || !strings.Contains(body, http.StatusText(503)) {
		t.Fatal("minimal errors, api", code, body, h)
	}
	if code, body, _ := g.get("a.test", "/x", ""); code != 200 || body != "ok /x" {
		t.Fatal("2xx passes", code, body)
	}
	// The challenge survives: a Basic-auth app still logs in.
	if code, body, h := g.get("a.test", "/login", "text/html"); code != 401 || h.Get("WWW-Authenticate") != `Basic realm="app"` || h.Get("X-Debug") != "" || strings.Contains(body, "who are you") || !strings.Contains(body, "<!doctype html>") {
		t.Fatal("minimal errors, 401 challenge", code, h, body)
	}
	if code, _, h := g.get("a.test", "/moved", ""); code != 302 || h.Get("Location") != "/x" {
		t.Fatal("3xx passes", code, h)
	}
	// A rule that matches wins over the toggle.
	pageID := tree.SlotID(tree.Address{Host: "a.test"}, true, "page")
	tr = treeApply(t, tr, treeOp(t, tree.OpErrorAdd, host+"/", tree.ErrorValue{Rule: tree.ErrorRule{Match: []string{"500"}, To: pageID}}))
	g.m.SetTree(4, tr, treeTestResolver)
	if code, body, _ := g.get("a.test", "/page", "text/html"); code != 503 || !strings.Contains(body, "점검") {
		t.Fatal("explicit rule loses to the toggle", code, body)
	}
	// Off again: the point held only the toggle and goes.
	tr = treeApply(t, tr, treeOp(t, tree.OpMinimalErrors, host, tree.MinimalErrorsValue{}))
	for _, p := range tr.Points {
		if p.Kind == tree.PointPort {
			t.Fatal("bare port point kept", p)
		}
	}
	g.m.SetTree(5, tr, treeTestResolver)
	if code, body, _ := g.get("a.test", "/api", ""); code != 503 || !strings.Contains(body, "secret") {
		t.Fatal("toggle off", code, body)
	}
}

// The reserved ACME place answers from the responder ahead of the gate
// and a switched-off host; the response is capped.
func TestTreeACMEPlaceAnswersFirst(t *testing.T) {
	g := newTreeRig(t, func(w http.ResponseWriter, r *http.Request) {})
	responder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "key "+r.Host+" "+r.URL.Path)
	}))
	defer responder.Close()
	if err := g.m.SetACMEResponder(strings.TrimPrefix(responder.URL, "http://"), nil); err != nil {
		t.Fatal(err)
	}
	host := "a.test:" + g.port
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, host+"/", tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200, Body: []byte("site")}}),
	)
	r, err := tree.Apply(tr, tree.Actor{Owner: tree.Owner{Kind: tree.OwnerCluster}, System: true}, []tree.Op{{Op: tree.OpACMEReserve, Address: "a.test"}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	tr = treeApply(t, r.Tree, treeOp(t, tree.OpEnable, "a.test", tree.EnableValue{Kind: tree.PointHost, On: false}))
	g.m.SetTree(3, tr, treeTestResolver)
	// HTTP-01 comes to :80: a gateway on port 80 (not listening) serves it.
	gw := &sharedGateway{manager: g.m, kind: "local", definition: Listener{Address: "127.0.0.1:80"}}
	serve := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "http://a.test"+path, nil)
		if !gw.serveTree(rec, req, "a.test") {
			t.Fatal("tree did not own", path)
		}
		return rec.Code, rec.Body.String()
	}
	// The gate is still closed and the host is off.
	if code, _ := serve("/"); code != 503 {
		t.Fatal("gate", code)
	}
	if code, body := serve("/.well-known/acme-challenge/tok"); code != 200 || body != "key a.test /.well-known/acme-challenge/tok" {
		t.Fatal("acme place", code, body)
	}
	g.m.OpenTree()
	if code, _ := serve("/"); code != 404 {
		t.Fatal("off host", code)
	}
	if code, body := serve("/.well-known/acme-challenge/tok"); code != 200 || !strings.HasPrefix(body, "key ") {
		t.Fatal("acme place while off", code, body)
	}
}

// testForward is a Routable that sends everything below its node to the
// backend in its config, with the path left below the node.
type testForward struct{}

func (testForward) Kind() tree.Kind { return tree.Kind{Module: "test", Name: "forward", Tag: 1} }
func (testForward) Compile(config json.RawMessage, _ []tree.ChildRef, _ bool) (tree.Handler, []string, error) {
	var a netip.AddrPort
	if err := json.Unmarshal(config, &a); err != nil {
		return nil, nil, err
	}
	return testForwardHandler{a}, nil, nil
}

type testForwardHandler struct{ a netip.AddrPort }

func (h testForwardHandler) Handle(r *tree.Request) (tree.Action, error) {
	if r.Rest == "/refuse" {
		return nil, errors.New("no target")
	}
	b := tree.ToBackend{Address: h.a.Addr().String(), Port: h.a.Port()}
	if r.Rest == "/slow" {
		// Requests 0 as registryroute sends: the Routable has no count.
		b.Limits, _ = json.Marshal(RouteLimits{TimeoutMS: 5000, IdleMS: 1000, ResponseMS: 100, BodyBytes: 1024})
	}
	return b, nil
}

func init() { tree.Register(testForward{}) }

// A Routable node runs its handler: ToBackend sends the path left below
// the node, a refusal ends as no-target, and a voted-off host stops it.
func TestTreeRoutableRunsHandler(t *testing.T) {
	g := newTreeRig(t, func(w http.ResponseWriter, r *http.Request) {})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		io.WriteString(w, "routable "+r.Host+" "+r.URL.Path)
	}))
	defer backend.Close()
	addr := netip.MustParseAddrPort(strings.TrimPrefix(backend.URL, "http://"))
	host := "a.test:" + g.port
	config, _ := json.Marshal(addr)
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, host+"/", tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200, Body: []byte("site")}}),
		treeOp(t, tree.OpRoutableSet, host+"/v2", tree.RoutableValue{Kind: tree.PointPath, Routable: &tree.RoutableRef{Kind: "test/forward:v1", Resolved: "test/forward:v1", Config: config}}),
	)
	g.m.SetTree(2, tr, treeTestResolver)
	g.m.OpenTree()
	if code, body, _ := g.get("a.test", "/v2/library/x", ""); code != 200 || body != "routable a.test /library/x" {
		t.Fatal("routable backend", code, body)
	}
	if code, body, _ := g.get("a.test", "/", ""); code != 200 || body != "site" {
		t.Fatal("slot beside the routable", code, body)
	}
	if code, _, _ := g.get("a.test", "/v2/refuse", ""); code != 404 {
		t.Fatal("refusal", code)
	}
	if code, _, _ := g.get("a.test", "/v2/slow", ""); code != 504 {
		t.Fatal("response wait limit", code)
	}
	// A Routable on a port group takes the whole path of that port (a
	// registry whose authority names a port other than 443).
	port := treeApply(t, tr,
		treeOp(t, tree.OpPortAdd, "a.test:"+g.port, tree.PortValue{Ports: []tree.Port{{Number: g.address.Port()}}}),
		treeOp(t, tree.OpRoutableSet, "a.test:"+g.port, tree.RoutableValue{Kind: tree.PointPort, Routable: &tree.RoutableRef{Kind: "test/forward:v1", Resolved: "test/forward:v1", Config: config}}),
	)
	g.m.SetTree(3, port, treeTestResolver)
	if code, body, _ := g.get("a.test", "/v2/library/x", ""); code != 200 || body != "routable a.test /v2/library/x" {
		t.Fatal("port routable", code, body)
	}
	if code, body, _ := g.get("a.test", "/", ""); code != 200 || body != "routable a.test /" {
		t.Fatal("port routable owns the whole path", code, body)
	}
	g.m.SetTree(4, tr, treeTestResolver)
	off := treeApply(t, tr, treeOp(t, tree.OpEnable, "a.test", tree.EnableValue{Kind: tree.PointHost, On: false}))
	g.m.SetTree(5, off, treeTestResolver)
	if code, _, _ := g.get("a.test", "/v2/library/x", ""); code != 404 {
		t.Fatal("off host ran the routable", code)
	}
}

// A plain port with Upgrade answers 308 to its secured sibling.
func TestTreePortUpgrade(t *testing.T) {
	m, err := Open(context.Background(), filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	on := true
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test/", tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200, Body: []byte("site")}}),
		treeOp(t, tree.OpPortUpdate, "a.test", tree.PortValue{Ports: []tree.Port{{Number: 80, Upgrade: &on}, {Number: 443, Secured: true}}}),
	)
	m.SetTree(1, tr, treeTestResolver)
	m.OpenTree()
	gw := &sharedGateway{manager: m, kind: "local", definition: Listener{Address: "127.0.0.1:80"}}
	rec := httptest.NewRecorder()
	if !gw.serveTree(rec, httptest.NewRequest("GET", "http://a.test/p?q=1", nil), "a.test") || rec.Code != 308 || rec.Header().Get("Location") != "https://a.test/p?q=1" {
		t.Fatal("upgrade", rec.Code, rec.Header())
	}
	// The ACME HTTP-01 path stays on plain HTTP (X8 step 6).
	rec = httptest.NewRecorder()
	gw.serveTree(rec, httptest.NewRequest("GET", "http://a.test/.well-known/acme-challenge/test", nil), "a.test")
	if rec.Code == 308 {
		t.Fatal("ACME challenge upgraded", rec.Header())
	}
}

// A node taken out of a host's Placement drops that host's cached key
// pairs when the tree arrives (X8 step 8); a host it still serves keeps
// them.
func TestTreePlacementDropsCertificates(t *testing.T) {
	m, err := Open(context.Background(), filepath.Join(t.TempDir(), "ingress.db"), boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	self := "jay2"
	m.self.Store(&self)
	gw := &sharedGateway{manager: m, kind: "external", definition: Listener{Address: "127.0.0.1:443"}}
	m.gatewayMu.Lock()
	m.gateways = map[string]*sharedGateway{"external": gw}
	m.gatewayMu.Unlock()
	site := tree.SlotValue{Kind: tree.SlotStatic, Static: &tree.Static{Status: 200, Body: []byte("site")}}
	tr := treeApply(t, tree.Tree{},
		treeOp(t, tree.OpDomainAdd, "a.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "a.test/", site),
		treeOp(t, tree.OpDomainAdd, "b.test", tree.DomainValue{}),
		treeOp(t, tree.OpSlotAdd, "b.test/", site),
	)
	m.SetTree(1, tr, treeTestResolver)
	m.certMu.Lock()
	m.certificateCache = map[string]certificateState{"a.test": {pairs: []CertificateVersion{{}}}, "b.test": {pairs: []CertificateVersion{{}}}}
	m.certMu.Unlock()
	tr = treeApply(t, tr, treeOp(t, tree.OpPlacementSet, "a.test", tree.PlacementValue{Kind: tree.PointHost, Placement: []tree.Place{{Node: "vps1", Gateway: "external"}}}))
	m.SetTree(2, tr, treeTestResolver)
	m.certMu.Lock()
	_, a := m.certificateCache["a.test"]
	_, b := m.certificateCache["b.test"]
	m.certMu.Unlock()
	if a || !b {
		t.Fatal("placement prune", a, b)
	}
}
