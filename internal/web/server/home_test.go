// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/store"
)

// The home summary answers every section for an administrator, lists only
// the tenants the caller belongs to, and carries the caller's alarms.
func TestHomeSummary(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	code, out := f.do("GET", "/api/v1/home", nil)
	if code != 200 {
		t.Fatalf("home: %d %v", code, out)
	}
	if errs, _ := out["errors"].([]any); len(errs) != 0 {
		t.Fatalf("section errors: %v", errs) // denied reads stay null, not errors
	}
	cluster := out["cluster"].(map[string]any)
	if nodes, _ := cluster["nodes"].(map[string]any); nodes == nil || nodes["state"] == nil {
		t.Fatalf("nodes tile: %v", cluster)
	}
	tenants, _ := out["tenants"].([]any)
	if len(tenants) == 0 {
		t.Fatalf("tenants: %v", out)
	}
	prev := ""
	for _, x := range tenants {
		tn := x.(map[string]any)
		id := tn["id"].(string)
		if id < prev || tn["role"] == "" || tn["state"] == nil {
			t.Fatalf("tenant card: %v", tenants)
		}
		prev = id
	}
	if out["alarms"] == nil || out["asOf"] == "" {
		t.Fatalf("alarms/asOf: %v", out)
	}
}

func TestHomeAlarmsWindow(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	_, me := f.do("GET", "/api/v1/auth/session", nil)
	user, _ := me["user"].(map[string]any)["id"].(string)
	if user == "" {
		t.Fatalf("session: %v", me)
	}
	now := f.srv.now()
	for i, n := range []*store.Notification{
		{User: user, ID: "n1", Kind: "op-failed", Severity: "error", Tenant: "shop", Title: "a", Action: true, CreatedAt: now.Add(-time.Hour)},
		{User: user, Kind: "deploy-done", Severity: "info", ID: "n2", Title: "b", CreatedAt: now.Add(-48 * time.Hour), ReadAt: now.Add(-47 * time.Hour)},
		{User: user, Kind: "deploy-done", Severity: "warning", ID: "n3", Title: "c", CreatedAt: now.Add(-48 * time.Hour)},
	} {
		if err := f.store.PutNotification(n); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	_, out := f.do("GET", "/api/v1/home", nil)
	a := out["alarms"].(map[string]any)
	counts := a["counts"].(map[string]any)
	if counts["all"].(float64) != 2 || counts["danger"].(float64) != 1 || counts["warning"].(float64) != 1 || counts["mine"].(float64) != 1 {
		t.Fatalf("counts: %v", a)
	}
	first := a["items"].([]any)[0].(map[string]any)
	if first["state"] != "new" || first["level"] != "warning" && first["level"] != "danger" {
		t.Fatalf("item: %v", first)
	}
}

// An administrator gets the full cluster tiles and only the tenants they
// are a member of.
func TestHomeSummaryAdmin(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	code, out := f.do("GET", "/api/v1/home", nil)
	if code != 200 {
		t.Fatalf("home: %d %v", code, out)
	}
	cluster := out["cluster"].(map[string]any)
	nodes, _ := cluster["nodes"].(map[string]any)
	if cluster["admin"] != true || nodes == nil || nodes["total"] == nil {
		t.Fatalf("admin tiles: %v (errors %v)", cluster, out["errors"])
	}
}

// previousLogin is the caller's last successful login before this
// session's: none on a first login, the earlier one after a second.
func TestHomePreviousLogin(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	if _, out := f.do("GET", "/api/v1/home", nil); out["previousLogin"] != nil {
		t.Fatalf("first login has a previous one: %v", out["previousLogin"])
	}
	_, first := f.do("GET", "/api/v1/me/sessions", nil)
	firstAt := first["items"].([]any)[0].(map[string]any)["at"].(string)
	fakeLogin(t, f, "alice")
	code, out := f.do("GET", "/api/v1/home", nil)
	p, _ := out["previousLogin"].(map[string]any)
	if code != 200 || p == nil || p["address"] != "127.0.0.1" || p["method"] != "password" || p["node"] != "node-a" {
		t.Fatalf("previous login: %d %v", code, out["previousLogin"])
	}
	at, _ := time.Parse(time.RFC3339Nano, firstAt)
	if int64(p["at"].(float64)) != at.Unix() {
		t.Fatalf("previous login is not the first session: %v vs %s", p, firstAt)
	}
}
