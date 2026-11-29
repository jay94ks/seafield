// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

type fakeExchange struct {
	w       *httptest.ResponseRecorder
	r       *http.Request
	backend *ToBackend
}

func (f *fakeExchange) Descend(string) error        { return nil }
func (f *fakeExchange) Backend(b ToBackend) error   { f.backend = &b; return nil }
func (f *fakeExchange) Writer() http.ResponseWriter { return f.w }
func (f *fakeExchange) Request() *http.Request      { return f.r }

func TestACMEChallengeRoutable(t *testing.T) {
	r, ok := Lookup(KindACME)
	if !ok {
		t.Fatal("acme/challenge:v1 is not registered")
	}
	if _, _, err := r.Compile([]byte(`{"x":1}`), nil, true); err == nil {
		t.Fatal("config accepted with an exact tag")
	}
	if _, w, err := r.Compile([]byte(`{"x":1}`), nil, false); err != nil || len(w) != 1 {
		t.Fatalf("latest: unknown config must be a warning: %v %v", w, err)
	}
	if _, _, err := r.Compile(nil, []ChildRef{{ID: "c", Key: "x", Slot: true}}, true); err == nil {
		t.Fatal("a child below the reserved place accepted")
	}
	h, _, err := r.Compile(nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	run := func(method, rest string) *fakeExchange {
		t.Helper()
		req := httptest.NewRequest(method, "http://shop.example.com"+ACMEPath+rest, nil)
		a, err := h.Handle(&Request{HTTP: req, Rest: rest, Port: 80})
		if err != nil {
			t.Fatal(err)
		}
		x := &fakeExchange{w: httptest.NewRecorder(), r: req}
		if err := a.Execute(x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	SetACMEResponder(netip.AddrPort{})
	if x := run("GET", "/tok1"); x.backend != nil || x.w.Code != 404 {
		t.Fatalf("no responder: %+v %d", x.backend, x.w.Code)
	}
	SetACMEResponder(netip.MustParseAddrPort("10.0.0.5:8402"))
	defer SetACMEResponder(netip.AddrPort{})
	for _, m := range []string{"GET", "HEAD"} {
		x := run(m, "/tok1")
		if x.backend == nil || x.backend.Address != "10.0.0.5" || x.backend.Port != 8402 || !x.backend.ForwardedFor || !x.backend.KeepPath || x.backend.TLS != nil {
			t.Fatalf("%s: %+v", m, x.backend)
		}
	}
	for _, c := range []struct{ method, rest string }{{"POST", "/tok1"}, {"GET", ""}, {"GET", "/"}, {"GET", "/a/b"}} {
		if x := run(c.method, c.rest); x.backend != nil || x.w.Code != 404 {
			t.Fatalf("%s %q: %+v %d", c.method, c.rest, x.backend, x.w.Code)
		}
	}
}
