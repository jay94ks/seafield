// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/store"
)

// An app's history joins every user's web ops aimed at it with sfcd's app
// revisions, newest first, and pages with the cursor it gives.
func TestAppHistoryJoinsWebOpsAndRevisions(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	now := f.srv.now()
	for i, o := range []*store.Op{
		{ID: "op-bob-restart", User: "u-bob", Username: "bob", Action: "restart-task", Tenant: "shop", Target: "app/php-shop", State: store.OpApplied, SubmittedAt: now.Add(-time.Minute)},
		{ID: "op-carol-ingress", User: "u-carol", Username: "carol", Action: "set-ingress", Tenant: "shop", Target: "app/php-shop/ingress", State: store.OpRejected, ErrorCode: "conflict", SubmittedAt: now.Add(-2 * time.Minute)},
		{ID: "op-other-app", User: "u-bob", Username: "bob", Action: "restart-task", Tenant: "shop", Target: "app/other", State: store.OpApplied, SubmittedAt: now},
		{ID: "op-other-tenant", User: "u-bob", Username: "bob", Action: "restart-task", Tenant: "payments", Target: "app/php-shop", State: store.OpApplied, SubmittedAt: now},
	} {
		o.UpdatedAt = o.SubmittedAt
		if _, err := f.store.CreateOp(o); err != nil {
			t.Fatalf("op %d: %v", i, err)
		}
	}
	code, out := f.do("GET", "/api/v1/t/shop/apps/php-shop/ops", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) < 3 {
		t.Fatalf("history: %d %v", code, out)
	}
	ids := map[string]map[string]any{}
	sources := map[string]int{}
	for _, x := range items {
		row := x.(map[string]any)
		ids[row["id"].(string)] = row
		sources[row["source"].(string)]++
	}
	if ids["op-bob-restart"] == nil || ids["op-carol-ingress"] == nil || ids["op-other-app"] != nil || ids["op-other-tenant"] != nil {
		t.Fatalf("web rows: %v", items)
	}
	if r := ids["op-carol-ingress"]; r["submitter"] != "carol" || r["result"].(map[string]any)["code"] != "conflict" {
		t.Fatalf("carol row: %v", r)
	}
	if sources["sfcd"] == 0 {
		t.Fatalf("no revision rows: %v", items)
	}
	if items[0].(map[string]any)["id"] != "op-bob-restart" {
		t.Fatalf("newest first: %v", items)
	}
	// One row a page walks the whole list without repeats.
	seen := map[string]bool{}
	cursor := ""
	for range len(items) + 1 {
		path := "/api/v1/t/shop/apps/php-shop/ops?limit=1"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		_, p := f.do("GET", path, nil)
		page := p["items"].([]any)
		if len(page) == 1 {
			id := page[0].(map[string]any)["id"].(string)
			if seen[id] {
				t.Fatalf("repeat %s", id)
			}
			seen[id] = true
		}
		next, _ := p["next"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if len(seen) != len(items) {
		t.Fatalf("paged %d of %d", len(seen), len(items))
	}
	if code, _ := f.do("GET", "/api/v1/t/shop/apps/php-shop/ops?cursor=bad", nil); code != 400 {
		t.Fatalf("bad cursor: %d", code)
	}
}

// A standalone container's history is the web's ops aimed at it, once sfcd
// lets the caller read the container; a tenant the caller cannot read
// answers no rows.
func TestStandaloneHistory(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	_, list := f.do("GET", "/api/v1/t/shop/standalone", nil)
	name := list["items"].([]any)[0].(map[string]any)["name"].(string)
	now := f.srv.now()
	for _, o := range []*store.Op{
		{ID: "op-up", User: "u-bob", Username: "bob", Action: "standalone-up", Tenant: "shop", Target: name, State: store.OpApplied, SubmittedAt: now.Add(-time.Hour)},
		{ID: "op-stop", User: "u-bob", Username: "bob", Action: "standalone-stop", Tenant: "shop", Target: "standalone/" + name, State: store.OpApplied, SubmittedAt: now},
		{ID: "op-deploy-same-name", User: "u-bob", Username: "bob", Action: "deploy", Tenant: "shop", Target: name, State: store.OpApplied, SubmittedAt: now},
	} {
		o.UpdatedAt = o.SubmittedAt
		if _, err := f.store.CreateOp(o); err != nil {
			t.Fatal(err)
		}
	}
	code, out := f.do("GET", "/api/v1/t/shop/standalone/"+name+"/ops", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 2 || items[0].(map[string]any)["id"] != "op-stop" || items[1].(map[string]any)["id"] != "op-up" {
		t.Fatalf("standalone history: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/t/nope/apps/php-shop/ops", nil); code == 200 {
		t.Fatalf("unreadable tenant: %d %v", code, out)
	}
}

// A known app of the fake waits for a renewed request ledger.
func TestAppHistoryStatusNamesWhyRecordsStay(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	code, out := f.do("GET", "/api/v1/t/shop/apps/php-shop/history-status", nil)
	if code != 200 || out["supported"] != true || out["blocked"] != "ledger-not-renewed" || out["revision"] == nil {
		t.Fatal(code, out)
	}
}
