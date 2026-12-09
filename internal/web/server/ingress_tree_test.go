// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// The ingress tree on the fake: the cluster registers a domain for shop,
// shop adds a slot under it (planned first, then changed), reads it flat
// with its parent, and turns the slot off by its own revision.
func TestIngressTreeAPI(t *testing.T) {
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
	tree := func(path string) map[string]any {
		t.Helper()
		code, out := f.do("GET", path, nil)
		if code != 200 {
			t.Fatalf("%s: %d %v", path, code, out)
		}
		return out
	}

	fakeLogin(t, f, "alice")
	if code, out := f.do("GET", "/api/v1/cluster/ingress/tree", nil); code != 403 {
		t.Fatalf("alice cluster tree: %d %v", code, out)
	}
	fakeLogin(t, f, "admin")
	domain := map[string]any{"op": "domain-add", "address": "example.com", "value": map[string]any{"owner": map[string]any{"kind": "tenant", "tenant": "shop"}}}
	// The fixture's cluster-level shop.example.com would own the host below.
	seeded := map[string]any{"op": "domain-remove", "address": "shop.example.com"}
	if code, out := f.do("POST", "/api/v1/cluster/ingress/tree/changes", map[string]any{"opId": op(), "ops": []any{seeded, domain}}); opState(t, code, out) != "applied" {
		t.Fatalf("domain-add: %d %v", code, out)
	}

	fakeLogin(t, f, "alice")
	got := tree("/api/v1/t/shop/ingress/tree")
	if got["root"] != float64(got["revision"].(float64)) || len(got["mappables"].([]any)) == 0 || got["domains"].(map[string]any)["example.com"] == nil {
		t.Fatalf("shop tree: %v", got)
	}
	slot := map[string]any{"op": "slot-add", "address": "shop.example.com/", "value": map[string]any{"kind": "balance",
		"entries": []any{map[string]any{"target": map[string]any{"kind": "app", "tenant": "shop", "name": "php-shop", "service": "web", "port": 80}}}}}
	code, plan := f.do("POST", "/api/v1/t/shop/ingress/tree/plan", map[string]any{"ops": []any{slot}})
	if code != 200 || plan["code"] != nil || len(plan["changed"].([]any)) != 1 {
		t.Fatalf("plan: %d %v", code, plan)
	}
	code, plan = f.do("POST", "/api/v1/t/shop/ingress/tree/plan", map[string]any{"ops": []any{map[string]any{"op": "slot-add", "address": "elsewhere.org/", "value": slot["value"]}}})
	if code != 200 || plan["code"] != "INGRESS_DOMAIN_UNKNOWN" {
		t.Fatalf("refused plan: %d %v", code, plan)
	}
	// A stale expected is refused before anything is signed.
	if code, out := f.do("POST", "/api/v1/t/shop/ingress/tree/changes", map[string]any{"opId": op(), "ops": []any{slot}, "expected": 99}); code != 409 || errCode(out) != "INGRESS_REVISION_STALE" {
		t.Fatalf("stale change: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/t/shop/ingress/tree/changes", map[string]any{"opId": op(), "ops": []any{slot}}); opState(t, code, out) != "applied" {
		t.Fatalf("slot-add: %d %v", code, out)
	}
	got = tree("/api/v1/t/shop/ingress/tree")
	slots := got["slots"].([]any)
	if len(slots) != 1 {
		t.Fatalf("slots: %v", got)
	}
	row := slots[0].(map[string]any)
	if row["at"] != "shop.example.com" || row["parent"] == "" || row["kind"] != "balance" {
		t.Fatalf("slot row: %v", row)
	}
	id, rev := row["id"].(string), row["revision"].(float64)
	off := map[string]any{"op": "enable", "slot": id, "value": map[string]any{"on": false}}
	// Slot control takes only its own ops.
	if code, out := f.do("POST", "/api/v1/t/shop/ingress/slots/"+id+"/control", map[string]any{"opId": op(), "ops": []any{slot}}); code != 422 || errCode(out) != "INGRESS_OP_NOT_ALLOWED" {
		t.Fatalf("slot control with slot-add: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/t/shop/ingress/slots/"+id+"/control", map[string]any{"opId": op(), "ops": []any{off}, "expected": rev}); opState(t, code, out) != "applied" {
		t.Fatalf("slot off: %d %v", code, out)
	}
	if row := tree("/api/v1/t/shop/ingress/tree")["slots"].([]any)[0].(map[string]any); row["off"] != true {
		t.Fatalf("slot after off: %v", row)
	}
	// An untagged routable kind is signed with the tag it resolves to.
	rt := map[string]any{"op": "routable-set", "address": "shop.example.com", "value": map[string]any{"kind": "host", "routable": map[string]any{"kind": "ingress/host"}}}
	if code, out := f.do("POST", "/api/v1/t/shop/ingress/tree/changes", map[string]any{"opId": op(), "ops": []any{rt}}); opState(t, code, out) != "applied" {
		t.Fatalf("routable-set: %d %v", code, out)
	}
	resolved := ""
	for _, m := range tree("/api/v1/t/shop/ingress/tree")["mappables"].([]any) {
		if p, _ := m.(map[string]any)["point"].(map[string]any); p != nil && p["routable"] != nil {
			resolved, _ = p["routable"].(map[string]any)["resolved"].(string)
		}
	}
	if resolved != "ingress/host:v1" {
		t.Fatalf("resolved: %q", resolved)
	}
	bad := map[string]any{"op": "routable-set", "address": "shop.example.com", "value": map[string]any{"kind": "host", "routable": map[string]any{"kind": "ingress/nothing"}}}
	if code, out := f.do("POST", "/api/v1/t/shop/ingress/tree/plan", map[string]any{"ops": []any{bad}}); code != 422 || errCode(out) != "INGRESS_ROUTABLE_UNKNOWN" {
		t.Fatalf("unknown routable: %d %v", code, out)
	}
	// alice only reads payments.
	tree("/api/v1/t/payments/ingress/tree")
	if code, out := f.do("POST", "/api/v1/t/payments/ingress/tree/plan", map[string]any{"ops": []any{slot}}); code != 403 {
		t.Fatalf("viewer plan: %d %v", code, out)
	}
	big := map[string]any{"op": "slot-add", "address": "big.example.com/", "value": map[string]any{"kind": "static", "static": map[string]any{"status": 200, "body": strings.Repeat("A", 64<<10)}}}
	if code, out := f.do("POST", "/api/v1/t/shop/ingress/tree/plan", map[string]any{"ops": []any{big}}); code != 422 {
		t.Fatalf("big static: %d %v", code, out)
	}
}
