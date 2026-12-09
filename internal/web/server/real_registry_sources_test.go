// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/images"
)

// A tenant turns a cluster external registry off and back on through the
// web on real sfcd: the list marks the cluster row and its switch, the
// change is a delta with the read sourcesRevision, and an unknown or
// tenant-owned ID is refused before signing.
func TestRealServerTenantRegistrySources(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	c.Change(0, "shop", "create-tenant", 0, map[string]any{"ID": "shop"})
	c.Change(0, "hub-put", "put-external-registry", 0, control.ExternalRegistryPut{Spec: images.Source{ID: "hub", Authority: "registry.example.com", Repository: "**", Enabled: true, Auth: "none"}})
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	list := func() (map[string]any, map[string]any) {
		t.Helper()
		code, out := f.do("GET", "/api/v1/t/shop/external-registries", nil)
		items, _ := out["items"].([]any)
		if code != 200 || len(items) != 1 {
			t.Fatalf("list: %d %v", code, out)
		}
		return out, items[0].(map[string]any)
	}
	page, row := list()
	if row["id"] != "hub" || row["cluster"] != true || row["disabled"] != false || page["sourcesRevision"] != float64(0) {
		t.Fatalf("first: %v", page)
	}
	if code, out := f.do("PATCH", "/api/v1/t/shop/registry-sources", map[string]any{"opId": op(), "disable": []string{"hub"}}); opState(t, code, out) != "applied" {
		t.Fatalf("disable: %d %v", code, out)
	}
	c.Wait("source off", func() bool { _, row := list(); return row["disabled"] == true })
	// the cluster page counts the tenants that still use it
	c.Wait("cluster count", func() bool {
		_, out := f.do("GET", "/api/v1/cluster/external-registries", nil)
		items, _ := out["items"].([]any)
		if len(items) != 1 {
			return false
		}
		on, _ := items[0].(map[string]any)["tenants"].(map[string]any)
		return on != nil && on["enabled"] == float64(0) && on["total"] == float64(1)
	})
	if _, row := list(); row["tenants"] != nil {
		t.Fatalf("tenant page has tenants: %v", row)
	}
	page, _ = list()
	if page["sourcesRevision"] == float64(0) {
		t.Fatalf("revision after disable: %v", page)
	}
	if code, out := f.do("PATCH", "/api/v1/t/shop/registry-sources", map[string]any{"opId": op(), "enable": []string{"hub"}, "expected": page["sourcesRevision"]}); opState(t, code, out) != "applied" {
		t.Fatalf("enable: %d %v", code, out)
	}
	c.Wait("source on", func() bool { _, row := list(); return row["disabled"] == false })
	for _, bad := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"opId": op()}, 422},
		{map[string]any{"opId": op(), "disable": []string{"hub"}, "enable": []string{"hub"}}, 422},
		{map[string]any{"opId": op(), "disable": []string{"nobody"}}, 404},
	} {
		if code, out := f.do("PATCH", "/api/v1/t/shop/registry-sources", bad.body); code != bad.code {
			t.Fatalf("%v: %d %v", bad.body, code, out)
		}
	}
}
