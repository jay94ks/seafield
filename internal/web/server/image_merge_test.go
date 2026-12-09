// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// Image merging per node: read (all off), turn on at the read revision, the
// same value refused before signing, an unknown node and a stale revision
// not applied, the ops base reader, and a tenant manager denied.
func TestFakeImageMerge(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	code, out := f.do("GET", "/api/v1/image-merge", nil)
	if code != 200 || out["revision"] != float64(0) || len(out["on"].([]any)) != 0 {
		t.Fatalf("show: %d %v", code, out)
	}
	on := map[string]any{"opId": "d1b2c3d4-0000-4000-8000-000000000001", "revision": 0, "enabled": true}
	if code, out := f.do("POST", "/api/v1/nodes/node-a/image-merge", on); opState(t, code, out) != "applied" {
		t.Fatalf("on: %d %v", code, out)
	}
	code, out = f.do("GET", "/api/v1/image-merge", nil)
	if list := out["on"].([]any); code != 200 || out["revision"] != float64(1) || len(list) != 1 || list[0] != "node-a" {
		t.Fatalf("after: %d %v", code, out)
	}
	again := map[string]any{"opId": "d1b2c3d4-0000-4000-8000-000000000002", "revision": 1, "enabled": true}
	if code, out := f.do("POST", "/api/v1/nodes/node-a/image-merge", again); code != 422 || out["error"].(map[string]any)["code"] != "IMAGE_MERGE_UNCHANGED" {
		t.Fatalf("same value: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/nodes/node-a/image-merge", map[string]any{"opId": "d1b2c3d4-0000-4000-8000-000000000003", "revision": 1}); code != 422 {
		t.Fatalf("no enabled: %d %v", code, out)
	}
	unknown := map[string]any{"opId": "d1b2c3d4-0000-4000-8000-000000000004", "revision": 1, "enabled": true}
	if code, out := f.do("POST", "/api/v1/nodes/no-such-node/image-merge", unknown); opState(t, code, out) == "applied" {
		t.Fatalf("unknown node applied: %d %v", code, out)
	}
	stale := map[string]any{"opId": "d1b2c3d4-0000-4000-8000-000000000005", "revision": 0, "enabled": false}
	if code, out := f.do("POST", "/api/v1/nodes/node-a/image-merge", stale); opState(t, code, out) == "applied" {
		t.Fatalf("stale revision applied: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/ops/actions/set-image-merge/base", map[string]any{"payload": map[string]any{"Node": "node-a"}}); code != 200 || out["expected"] != float64(1) || out["found"] != true {
		t.Fatalf("base: %d %v", code, out)
	}
	off := map[string]any{"opId": "d1b2c3d4-0000-4000-8000-000000000006", "revision": 1, "enabled": false}
	if code, out := f.do("POST", "/api/v1/nodes/node-a/image-merge", off); opState(t, code, out) != "applied" {
		t.Fatalf("off: %d %v", code, out)
	}
	fakeLogin(t, f, "alice")
	if code, _ := f.do("GET", "/api/v1/image-merge", nil); code != 403 {
		t.Fatalf("non-admin read: %d", code)
	}
}
