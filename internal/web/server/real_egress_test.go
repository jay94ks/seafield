// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// The cluster administrator and a tenant manager change the outbound
// connection lists through the web on real sfcd: deltas with the read
// revision, the tenant inherits the cluster's lists, and the web refuses a
// private range, a denied entry and a stale revision before signing.
func TestRealServerEgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	c.Change(0, "shop", "create-tenant", 0, map[string]any{"ID": "shop"})
	alice, _ := realMembers(t, c)
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	get := func(url string) map[string]any {
		t.Helper()
		code, out := f.do("GET", url, nil)
		if code != 200 {
			t.Fatalf("get %s: %d %v", url, code, out)
		}
		return out
	}
	entries := func(v any) []string {
		var out []string
		for _, e := range v.([]any) {
			out = append(out, e.(map[string]any)["entry"].(string))
		}
		return out
	}
	// send applies one change and waits until the read shows it
	send := func(url string, body map[string]any) {
		t.Helper()
		before := get(url)["revision"].(float64)
		body["opId"], body["revision"] = op(), before
		if code, out := f.do("PATCH", url, body); opState(t, code, out) != "applied" {
			t.Fatalf("%s %v: %d %v", url, body, code, out)
		}
		c.Wait("egress changed", func() bool { return get(url)["revision"].(float64) != before })
	}

	v := get("/api/v1/cluster/egress")
	if v["revision"] != float64(0) || v["editable"] != true || len(v["own"].(map[string]any)["allow"].([]any)) != 0 {
		t.Fatalf("cluster first: %v", v)
	}
	send("/api/v1/cluster/egress", map[string]any{"allow": map[string]any{"add": []string{"1.1.1.0/24", "api.example.com"}}, "deny": map[string]any{"add": []string{"8.8.8.0/24"}}})
	v = get("/api/v1/cluster/egress")
	if got := entries(v["effective"]); len(got) != 2 || got[0] != "1.1.1.0/24" || got[1] != "api.example.com" {
		t.Fatalf("cluster effective: %v", v)
	}
	// a delta made from an older read is refused before signing
	if code, out := f.do("PATCH", "/api/v1/cluster/egress", map[string]any{"opId": op(), "revision": 0, "allow": map[string]any{"add": []string{"9.9.9.9"}}}); code != 409 {
		t.Fatalf("stale: %d %v", code, out)
	}
	if code, out := f.do("PATCH", "/api/v1/cluster/egress", map[string]any{"opId": op(), "revision": v["revision"]}); code != 422 {
		t.Fatalf("empty: %d %v", code, out)
	}
	// the base reader of the management change screen reads the same revision
	if code, b := f.do("POST", "/api/v1/ops/actions/configure-egress/base", map[string]any{"payload": map[string]any{"scope": map[string]any{}}}); code != 200 || b["expected"] != v["revision"] {
		t.Fatalf("base: %d %v", code, b)
	}

	if code, out := f.do("POST", "/api/v1/auth/logout", nil); code != 204 && code != 200 {
		t.Fatalf("logout: %d %v", code, out)
	}
	if code, out := keyLogin(f, "alice", alice.Private); code != 200 {
		t.Fatalf("alice login: %d %v", code, out)
	}
	url := "/api/v1/t/shop/egress"
	v = get(url)
	if v["revision"] != float64(0) || v["editable"] != true || len(entries(v["inherited"].(map[string]any)["allow"])) != 2 || len(entries(v["inherited"].(map[string]any)["deny"])) != 1 {
		t.Fatalf("tenant first: %v", v)
	}
	for _, bad := range []struct{ entry, code string }{{"10.1.0.0/16", "PRIVATE_ENTRY"}, {"8.8.8.8", "ENTRY_DENIED"}, {"not a host!", "INVALID_ENTRY"}} {
		code, out := f.do("PATCH", url, map[string]any{"opId": op(), "revision": 0, "allow": map[string]any{"add": []string{bad.entry}}})
		if e, _ := out["error"].(map[string]any); code != 422 || e["code"] != bad.code {
			t.Fatalf("%s: %d %v", bad.entry, code, out)
		}
	}
	send(url, map[string]any{"allow": map[string]any{"add": []string{"9.9.9.9"}}})
	v = get(url)
	if got := entries(v["effective"]); len(got) != 3 || got[2] != "9.9.9.9" {
		t.Fatalf("tenant effective: %v", v)
	}
	if own := v["own"].(map[string]any)["allow"].([]any); len(own) != 1 || own[0] != "9.9.9.9" {
		t.Fatalf("tenant own: %v", v)
	}
	// the cluster record stays the administrator's
	if code, out := f.do("PATCH", "/api/v1/cluster/egress", map[string]any{"opId": op(), "revision": 1, "allow": map[string]any{"add": []string{"9.9.9.9"}}}); code < 400 && opState(t, code, out) == "applied" {
		t.Fatalf("alice on cluster: %d %v", code, out)
	}
}

// An app's outbound connection view: its own list is its app.yaml
// x-sfc.egress, joined with the cluster's, a cluster deny removes an entry,
// and the view is never editable here.
func TestRealServerAppEgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 2)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	realShop(t, c)
	if code, out := f.do("PATCH", "/api/v1/cluster/egress", map[string]any{"opId": op(), "revision": 0, "allow": map[string]any{"add": []string{"1.1.1.0/24"}}, "deny": map[string]any{"add": []string{"9.9.9.9"}}}); opState(t, code, out) != "applied" {
		t.Fatalf("cluster egress: %d %v", code, out)
	}
	doc := "name: web\nservices:\n web:\n  image: docker.io/library/nginx@sha256:" + strings.Repeat("a", 64) + "\n  cpus: 0.1\n  mem_limit: 16m\n  networks: {app: {ipv4_address: 10.199.0.10}}\n  x-sfc: {node: " + srv1 + "}\nnetworks:\n app: {external: true, name: lan}\nx-sfc: {egress: [api.example.com, 9.9.9.9]}\n"
	if code, out := f.do("POST", "/api/v1/t/shop/apps/deploy", map[string]any{"opId": op(), "yaml": doc, "deployment": "prod"}); opState(t, code, out) != "applied" {
		t.Fatalf("deploy: %d %v", code, out)
	}
	var v map[string]any
	c.Wait("app egress", func() bool {
		var code int
		code, v = f.do("GET", "/api/v1/t/shop/apps/web/egress", nil)
		return code == 200 && len(v["own"].(map[string]any)["allow"].([]any)) == 2
	})
	removed, _ := v["removed"].([]any)
	if v["revision"] != float64(0) || v["editable"] != false || len(v["own"].(map[string]any)["deny"].([]any)) != 0 || len(removed) != 1 {
		t.Fatalf("app view: %v", v)
	}
	if r := removed[0].(map[string]any); r["entry"] != "9.9.9.9" || r["from"].(map[string]any)["level"] != "app" || r["deniedBy"].(map[string]any)["level"] != "cluster" {
		t.Fatalf("removed: %v", removed)
	}
	var effective []string
	for _, e := range v["effective"].([]any) {
		effective = append(effective, e.(map[string]any)["entry"].(string))
	}
	if len(effective) != 2 || !slices.Contains(effective, "1.1.1.0/24") || !slices.Contains(effective, "api.example.com") {
		t.Fatalf("effective: %v", v)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/apps/missing/egress", nil); code != 403 {
		t.Fatalf("missing app: %d %v", code, out)
	}
}

// A cluster app's own outbound list through the web on real sfcd: automatic
// until it has an entry, single addresses and domains only, no deny list,
// the cluster deny applies and a tenant member cannot change it.
func TestRealServerClusterAppEgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	c.Change(0, "shop", "create-tenant", 0, map[string]any{"ID": "shop"})
	alice, _ := realMembers(t, c)
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	url := "/api/v1/cluster-apps/web/egress"
	get := func() map[string]any {
		t.Helper()
		code, out := f.do("GET", url, nil)
		if code != 200 {
			t.Fatalf("get: %d %v", code, out)
		}
		return out
	}
	if code, out := f.do("PATCH", "/api/v1/cluster/egress", map[string]any{"opId": op(), "revision": 0, "allow": map[string]any{"add": []string{"1.1.1.0/24"}}, "deny": map[string]any{"add": []string{"8.8.8.8"}}}); opState(t, code, out) != "applied" {
		t.Fatalf("cluster egress: %d %v", code, out)
	}
	c.Wait("cluster deny inherited", func() bool { return len(get()["inherited"].(map[string]any)["deny"].([]any)) == 1 })
	v := get()
	if v["automatic"] != true || v["editable"] != true || v["revision"] != float64(0) || len(v["own"].(map[string]any)["allow"].([]any)) != 0 {
		t.Fatalf("first: %v", v)
	}
	for _, bad := range []map[string]any{
		{"allow": map[string]any{"add": []string{"10.1.0.0/16"}}},
		{"allow": map[string]any{"add": []string{"8.8.8.8"}}},
		{"deny": map[string]any{"add": []string{"9.9.9.9"}}},
	} {
		bad["opId"], bad["revision"] = op(), 0
		if code, out := f.do("PATCH", url, bad); code != 422 {
			t.Fatalf("%v: %d %v", bad, code, out)
		}
	}
	if code, out := f.do("PATCH", url, map[string]any{"opId": op(), "revision": 0, "allow": map[string]any{"add": []string{"api.example.com"}}}); opState(t, code, out) != "applied" {
		t.Fatalf("add: %d %v", code, out)
	}
	c.Wait("cluster app list", func() bool { return get()["automatic"] == false })
	if own := get()["own"].(map[string]any)["allow"].([]any); len(own) != 1 || own[0] != "api.example.com" {
		t.Fatalf("own: %v", own)
	}

	if code, out := f.do("POST", "/api/v1/auth/logout", nil); code != 204 && code != 200 {
		t.Fatalf("logout: %d %v", code, out)
	}
	if code, out := keyLogin(f, "alice", alice.Private); code != 200 {
		t.Fatalf("alice login: %d %v", code, out)
	}
	if code, out := f.do("PATCH", url, map[string]any{"opId": op(), "revision": get()["revision"], "allow": map[string]any{"add": []string{"9.9.9.9"}}}); code < 400 && opState(t, code, out) == "applied" {
		t.Fatalf("alice changed the cluster app: %d %v", code, out)
	}
}
