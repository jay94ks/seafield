// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Handing a host to an app (delegate) and choosing how a balance slot
// picks its entries (rotation in slot-update, weight in entry-update) go
// through the same tree change API; nothing is special-cased in the web.
func TestIngressTreeDelegateAndRotation(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := sfc.NewFake(sfc.DefaultFixture())
	fake.StrictRoots(true)
	hs := httptest.NewServer(New(Options{Client: fake, Store: st, Logger: discardLogger()}))
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	f := &fixture{t: t, store: st, http: hs}
	f.hc = hs.Client()
	f.hc.Jar = jar
	n := 0
	op := func() string { n++; return fmt.Sprintf("ab12c3d4-0000-4000-8000-%012d", n) }
	change := func(path string, ops ...any) {
		t.Helper()
		if code, out := f.do("POST", path, map[string]any{"opId": op(), "ops": ops}); opState(t, code, out) != "applied" {
			t.Fatalf("%s %v: %d %v", path, ops, code, out)
		}
	}

	fakeLogin(t, f, "admin")
	change("/api/v1/cluster/ingress/tree/changes",
		map[string]any{"op": "domain-remove", "address": "shop.example.com"},
		map[string]any{"op": "domain-add", "address": "example.com", "value": map[string]any{"owner": map[string]any{"kind": "tenant", "tenant": "shop"}}})

	fakeLogin(t, f, "alice")
	owner := map[string]any{"kind": "app", "tenant": "shop", "app": "php-shop"}
	change("/api/v1/t/shop/ingress/tree/changes", map[string]any{"op": "delegate", "address": "api.example.com", "value": map[string]any{"kind": "host", "owner": owner}})
	_, got := f.do("GET", "/api/v1/t/shop/ingress/tree", nil)
	var point map[string]any
	for _, x := range got["mappables"].([]any) {
		if m := x.(map[string]any); m["at"] == "api.example.com" {
			point, _ = m["point"].(map[string]any)
		}
	}
	if point == nil || fmt.Sprint(point["owner"]) != fmt.Sprint(owner) {
		t.Fatalf("delegated point: %v", got["mappables"])
	}

	target := func(svc string) map[string]any {
		return map[string]any{"target": map[string]any{"kind": "app", "tenant": "shop", "name": "php-shop", "service": svc, "port": 80}}
	}
	change("/api/v1/t/shop/ingress/tree/changes", map[string]any{"op": "slot-add", "address": "api.example.com/", "value": map[string]any{"kind": "balance", "entries": []any{target("web"), target("web2")}}})
	_, got = f.do("GET", "/api/v1/t/shop/ingress/tree", nil)
	row := got["slots"].([]any)[0].(map[string]any)
	id := row["id"].(string)
	change("/api/v1/t/shop/ingress/tree/changes", map[string]any{"op": "slot-update", "slot": id, "value": map[string]any{"kind": "balance", "rotation": map[string]any{"method": "hash", "key": "cookie:sid"}}})
	_, got = f.do("GET", "/api/v1/t/shop/ingress/tree", nil)
	row = got["slots"].([]any)[0].(map[string]any)
	rot, _ := row["rotation"].(map[string]any)
	if rot == nil || rot["method"] != "hash" || rot["key"] != "cookie:sid" || len(row["entries"].([]any)) != 2 {
		t.Fatalf("rotation: %v", row)
	}
}
