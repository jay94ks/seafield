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

// Cluster built-in registries (sfcd #1122) on the fake: a tenant page lists
// them first and read-only; the cluster page is the system administrator's.
func TestClusterRegistries(t *testing.T) {
	fx := sfc.DefaultFixture()
	fx.Registries = append(fx.Registries, sfc.FixtureRegistry{Tenant: "", ID: "mirror", Endpoint: "mirror.sfc.local", Revision: 3, Generation: 1, Active: true})
	st, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fake := sfc.NewFake(fx)
	fake.StrictRoots(true)
	hs := httptest.NewServer(New(Options{Client: fake, Store: st, Logger: discardLogger()}))
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	f := &fixture{t: t, store: st, http: hs}
	f.hc = hs.Client()
	f.hc.Jar = jar

	n := 0
	op := func() string { n++; return fmt.Sprintf("ab12c3d4-0000-4000-8000-%012d", n) }
	list := func(path string) []any {
		code, out := f.do("GET", path, nil)
		if code != 200 {
			t.Fatalf("%s: %d %v", path, code, out)
		}
		return out["items"].([]any)
	}

	fakeLogin(t, f, "alice")
	items := list("/api/v1/t/shop/registries")
	if len(items) < 2 || items[0].(map[string]any)["id"] != "mirror" || items[0].(map[string]any)["cluster"] != true || items[1].(map[string]any)["cluster"] != nil {
		t.Fatalf("tenant page: %v", items)
	}
	// A tenant route does not reach the cluster row.
	if code, out := f.do("POST", "/api/v1/t/shop/registries/mirror/stop", map[string]any{"opId": op()}); code != 404 {
		t.Fatalf("tenant stop of cluster row: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/cluster/registries", nil); code != 403 {
		t.Fatalf("alice cluster page: %d %v", code, out)
	}

	fakeLogin(t, f, "admin")
	items = list("/api/v1/cluster/registries")
	if len(items) != 1 || items[0].(map[string]any)["id"] != "mirror" || items[0].(map[string]any)["status"] != "serving" {
		t.Fatalf("cluster page: %v", items)
	}
	// "M of N tenants on": no tenant turned mirror off in the fake
	if on, _ := items[0].(map[string]any)["tenants"].(map[string]any); on == nil || on["total"] == float64(0) || on["enabled"] != on["total"] {
		t.Fatalf("cluster page tenants: %v", items[0])
	}
	if r := list("/api/v1/t/shop/registries")[0].(map[string]any); r["tenants"] != nil {
		t.Fatalf("tenant page tenants: %v", r)
	}
	row := func() map[string]any { return list("/api/v1/cluster/registries")[0].(map[string]any) } // mirror sorts first
	lim := row()["limits"].(map[string]any)
	lim["maxRequests"] = 8
	if code, out := f.do("PUT", "/api/v1/cluster/registries/mirror", map[string]any{"opId": op(), "limits": lim}); opState(t, code, out) != "applied" {
		t.Fatalf("edit: %d %v", code, out)
	}
	if r := row(); r["limits"].(map[string]any)["maxRequests"] != float64(8) || r["revision"] != float64(4) || r["tenant"] != "" {
		t.Fatalf("edited: %v", r)
	}
	// Create: the Volume first, then the registry once it is Ready.
	create := func() (int, map[string]any) {
		return f.do("PUT", "/api/v1/cluster/registries/other", map[string]any{"opId": op(), "authority": "other.sfc.local:5443"})
	}
	if code, out := create(); code != 409 || errCode(out) != "no-volume" {
		t.Fatalf("create without volume: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/cluster/registries/other/volume", nil); code != 404 {
		t.Fatalf("no volume yet: %d %v", code, out)
	}
	vol := func() (int, map[string]any) {
		return f.do("POST", "/api/v1/cluster/registries/other/volume", map[string]any{"opId": op(), "node": "node-a", "capacityBytes": 1 << 30})
	}
	if code, out := vol(); opState(t, code, out) != "applied" {
		t.Fatalf("volume: %d %v", code, out)
	}
	if code, out := vol(); code != 409 || errCode(out) != "has-volume" {
		t.Fatalf("second volume: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/cluster/registries/other/volume", nil); code != 200 || out["phase"] != "Ready" || out["node"] != "node-a" || out["name"] != "data" {
		t.Fatalf("volume row: %d %v", code, out)
	}
	if code, out := create(); opState(t, code, out) != "applied" {
		t.Fatalf("create: %d %v", code, out)
	}
	items = list("/api/v1/cluster/registries")
	if len(items) != 2 || items[1].(map[string]any)["id"] != "other" || items[1].(map[string]any)["node"] != "node-a" || items[1].(map[string]any)["address"] != "0.0.0.0:5443" ||
		items[1].(map[string]any)["limits"].(map[string]any)["blobs"].(map[string]any)["totalBytes"] != float64(1<<30) {
		t.Fatalf("created: %v", items)
	}
	fakeLogin(t, f, "alice")
	if code, out := vol(); code != 403 && opState(t, code, out) != "failed" {
		t.Fatalf("alice volume: %d %v", code, out)
	}
	fakeLogin(t, f, "admin")
	for _, ref := range []string{"builtin/nope", "nope", "external/mirror"} {
		if code, out := f.do("PATCH", "/api/v1/t/shop/registry-sources", map[string]any{"opId": op(), "disable": []string{ref}}); code != 404 {
			t.Fatalf("registry-sources %s: %d %v", ref, code, out)
		}
	}
	act := func(verb string) (int, map[string]any) {
		return f.do("POST", "/api/v1/cluster/registries/mirror/"+verb, map[string]any{"opId": op()})
	}
	if code, out := act("delete"); code != 409 {
		t.Fatalf("delete running: %d %v", code, out)
	}
	if code, out := act("stop"); opState(t, code, out) != "applied" {
		t.Fatalf("stop: %d %v", code, out)
	}
	if code, out := act("delete"); opState(t, code, out) != "applied" {
		t.Fatalf("delete: %d %v", code, out)
	}
	if r := row(); r["status"] != "deleted" {
		t.Fatalf("deleted: %v", r)
	}
	// The registry's own Volume: none for mirror (404); other's goes after
	// the registry is deleted.
	if code, out := f.do("DELETE", "/api/v1/cluster/registries/nope/volume", map[string]any{"opId": op()}); code != 404 {
		t.Fatalf("no volume delete: %d %v", code, out)
	}
	for _, verb := range []string{"stop", "delete"} {
		if code, out := f.do("POST", "/api/v1/cluster/registries/other/"+verb, map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
			t.Fatalf("other %s: %d %v", verb, code, out)
		}
	}
	if code, out := f.do("DELETE", "/api/v1/cluster/registries/other/volume", map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("volume delete: %d %v", code, out)
	}
	// A deleted cluster registry leaves the tenant pages.
	for _, it := range list("/api/v1/t/shop/registries") {
		if it.(map[string]any)["id"] == "mirror" {
			t.Fatalf("deleted cluster row on tenant page: %v", it)
		}
	}
}
