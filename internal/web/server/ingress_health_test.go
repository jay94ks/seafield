// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/web/seal"
)

// Down backends on the fake: every node's list, the per-tenant view, the
// check of down backends only, and a bad node name.
func TestIngressHealth(t *testing.T) {
	f, fake := newFakeFixture(t)
	fake.SetBackendDown("node-b", []ingress.BackendDown{
		{Key: "shop/php-shop", Tenant: "shop", App: "php-shop", Service: "web", Backend: "10.0.0.5:80", Generation: 3, At: 1000, LateAt: 181000},
		{Key: "payments/api", Tenant: "payments", App: "api", Service: "api", Backend: "10.0.0.9:8080", Generation: 1, At: 2000, RecheckAt: 182000},
	})
	fake.SetBackendDown("node-c", []ingress.BackendDown{
		{Key: "sfc-system/web", Service: "web", Backend: "10.254.0.2:80", Generation: 1, At: 3000},
	})
	fakeLogin(t, f, "admin")
	code, out := f.do("GET", "/api/v1/ingress/health", nil)
	items, _ := out["items"].([]any)
	nodes, _ := out["nodes"].([]any)
	if code != 200 || len(items) != 3 || len(nodes) != 3 {
		t.Fatalf("admin list: %d %v", code, out)
	}
	if r := items[0].(map[string]any); r["node"] != "node-b" || r["key"] != "payments/api" || r["recheckAt"] != float64(182000) || r["generation"] != float64(1) {
		t.Fatalf("row: %v", r)
	}
	if code, out := f.do("GET", "/api/v1/ingress/health?node=node-c", nil); code != 200 || len(out["items"].([]any)) != 1 || len(out["nodes"].([]any)) != 1 {
		t.Fatalf("node-c: %d %v", code, out)
	}
	if code, _ := f.do("GET", "/api/v1/ingress/health?node=..", nil); code != 422 {
		t.Fatalf("bad node: %d", code)
	}

	// alice may not read the member list: without the automation account
	// the web cannot name the nodes and the list is empty.
	fakeLogin(t, f, "alice")
	if code, out := f.do("GET", "/api/v1/ingress/health", nil); code != 200 || len(out["items"].([]any)) != 0 || len(out["nodes"].([]any)) != 0 {
		t.Fatalf("alice without automation: %d %v", code, out)
	}
	fakeLogin(t, f, "admin")
	box, _ := seal.Open(t.TempDir(), bytes.Repeat([]byte{3}, seal.KeySize))
	f.srv.opt.Seal = box
	makeAutomation(t, f, "sfc-web", "a1b2c3d4-0000-4000-8000-0000000000e1", true, true)

	// alice manages shop and views payments: she sees both tenants' rows
	// on node-b only (not the cluster app's on node-c), and checks only
	// shop's.
	fakeLogin(t, f, "alice")
	if code, out := f.do("GET", "/api/v1/ingress/health", nil); code != 200 || len(out["nodes"].([]any)) != 1 {
		t.Fatalf("alice nodes: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/ingress/health", nil); code != 200 || len(out["items"].([]any)) != 2 {
		t.Fatalf("alice list: %d %v", code, out)
	}
	code, out = f.do("POST", "/api/v1/ingress/health/check", map[string]any{})
	if code != 200 || out["checked"] != float64(1) || len(out["items"].([]any)) != 1 {
		t.Fatalf("alice check: %d %v", code, out)
	}
	if r := out["items"].([]any)[0].(map[string]any); r["tenant"] != "payments" {
		t.Fatalf("left after alice's check: %v", r)
	}

	fakeLogin(t, f, "admin")
	code, out = f.do("POST", "/api/v1/ingress/health/check", map[string]any{"node": "node-c"})
	if code != 200 || out["checked"] != float64(1) || len(out["nodes"].([]any)) != 1 || len(out["items"].([]any)) != 0 {
		t.Fatalf("admin check node-c: %d %v", code, out)
	}
	code, out = f.do("POST", "/api/v1/ingress/health/check", map[string]any{})
	if code != 200 || out["checked"] != float64(1) || len(out["items"].([]any)) != 0 {
		t.Fatalf("admin check all: %d %v", code, out)
	}
}

// On real sfcd: the test cluster runs no ingress, so its node answers as
// unavailable with nothing down, and a check checks nothing.
func TestRealServerIngressHealth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	var code int
	var out map[string]any
	c.Wait("node-0 listed", func() bool {
		code, out = f.do("GET", "/api/v1/ingress/health", nil)
		nodes, _ := out["nodes"].([]any)
		return code == 200 && len(nodes) == 1
	})
	n := out["nodes"].([]any)[0].(map[string]any)
	if n["node"] != "node-0" || n["error"] != nil || len(out["items"].([]any)) != 0 {
		t.Fatalf("list: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/ingress/health/check", map[string]any{}); code != 200 || out["checked"] != nil {
		t.Fatalf("check: %d %v", code, out)
	}
}
