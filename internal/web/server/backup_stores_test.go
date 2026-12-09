// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// Backup stores: each node's default store, add a node-path store, s3 not
// yet (0.1.1), set its tenants and keep as a delta, remove it, the default
// never removed, a tenant's view without paths, and a non-admin denied.
func TestFakeBackupStores(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	code, out := f.do("GET", "/api/v1/backup-stores", nil)
	stores, _ := out["stores"].([]any)
	if code != 200 || out["revision"] != float64(0) || out["admin"] != true || len(stores) == 0 {
		t.Fatalf("list: %d %v", code, out)
	}
	first := stores[0].(map[string]any)
	if first["name"] != "default" || first["default"] != true || first["allTenants"] != true || first["kind"] != "node-path" {
		t.Fatalf("default store: %v", first)
	}
	kinds := out["kinds"].([]any)
	if len(kinds) != 2 || kinds[1].(map[string]any)["kind"] != "s3" || kinds[1].(map[string]any)["available"] != false || kinds[1].(map[string]any)["since"] != "0.1.1" {
		t.Fatalf("kinds: %v", kinds)
	}
	s3 := map[string]any{"opId": "e1b2c3d4-0000-4000-8000-000000000001", "revision": 0, "add": map[string]any{"kind": "s3", "node": "node-a", "name": "s3-main", "path": "/x"}}
	if code, out := f.do("POST", "/api/v1/backup-stores", s3); code != 422 || out["error"].(map[string]any)["code"] != "kind-unavailable" {
		t.Fatalf("s3: %d %v", code, out)
	}
	add := map[string]any{"opId": "e1b2c3d4-0000-4000-8000-000000000002", "revision": 0, "add": map[string]any{"kind": "node-path", "node": "node-a", "name": "disk2", "path": "/mnt/disk2/backups", "tenants": []string{"shop"}, "keep": 3}}
	if code, out := f.do("POST", "/api/v1/backup-stores", add); opState(t, code, out) != "applied" {
		t.Fatalf("add: %d %v", code, out)
	}
	two := map[string]any{"opId": "e1b2c3d4-0000-4000-8000-000000000003", "revision": 1, "add": map[string]any{"kind": "node-path", "node": "node-a", "name": "x"}, "remove": map[string]any{"node": "node-a", "name": "disk2"}}
	if code, _ := f.do("POST", "/api/v1/backup-stores", two); code != 422 {
		t.Fatalf("two changes: %d", code)
	}
	keep := 5
	set := map[string]any{"opId": "e1b2c3d4-0000-4000-8000-000000000004", "revision": 1, "set": map[string]any{"node": "node-a", "name": "disk2", "keep": keep}}
	if code, out := f.do("POST", "/api/v1/backup-stores", set); opState(t, code, out) != "applied" {
		t.Fatalf("set: %d %v", code, out)
	}
	code, out = f.do("GET", "/api/v1/backup-stores", nil)
	var disk2 map[string]any
	for _, x := range out["stores"].([]any) {
		if m := x.(map[string]any); m["id"] == "node-a/disk2" {
			disk2 = m
		}
	}
	if code != 200 || out["revision"] != float64(2) || disk2 == nil || disk2["keep"] != float64(5) || disk2["path"] != "/mnt/disk2/backups" || disk2["recorded"] != true {
		t.Fatalf("after set: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/ops/actions/set-backup-store/base", map[string]any{"payload": map[string]any{}}); code != 200 || out["expected"] != float64(2) {
		t.Fatalf("base: %d %v", code, out)
	}
	if code, _ := f.do("POST", "/api/v1/backup-stores", map[string]any{"opId": "e1b2c3d4-0000-4000-8000-000000000005", "revision": 2, "remove": map[string]any{"node": "node-a", "name": "default"}}); code != 422 {
		t.Fatalf("remove default: %d", code)
	}
	if code, out := f.do("POST", "/api/v1/backup-stores", map[string]any{"opId": "e1b2c3d4-0000-4000-8000-000000000006", "revision": 2, "remove": map[string]any{"node": "node-a", "name": "disk2"}}); opState(t, code, out) != "applied" {
		t.Fatalf("remove: %d %v", code, out)
	}
	fakeLogin(t, f, "alice")
	if code, _ := f.do("GET", "/api/v1/backup-stores", nil); code != 403 {
		t.Fatalf("non-admin read: %d", code)
	}
	code, out = f.do("GET", "/api/v1/backup-stores?tenant=shop", nil)
	if code != 200 || out["admin"] != false {
		t.Fatalf("tenant read: %d %v", code, out)
	}
	for _, x := range out["stores"].([]any) {
		if _, ok := x.(map[string]any)["path"]; ok {
			t.Fatalf("tenant sees a path: %v", x)
		}
	}
}
