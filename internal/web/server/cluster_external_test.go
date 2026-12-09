// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// The cluster external registries: a system administrator adds one on the
// cluster path, it lists there and on a tenant page (cluster: true), and a
// tenant member cannot read the cluster path.
func TestClusterExternalRegistries(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	code, out := f.do("GET", "/api/v1/cluster/external-registries", nil)
	if code != 200 {
		t.Fatalf("list: %d %v", code, out)
	}
	before := len(out["items"].([]any))
	put := map[string]any{"opId": "dab2c3d4-0000-4000-8000-000000000001", "authority": "mirror.example.com", "repository": "**", "auth": "none"}
	if code, out := f.do("PUT", "/api/v1/cluster/external-registries/mirror", put); opState(t, code, out) != "applied" {
		t.Fatalf("put: %d %v", code, out)
	}
	code, out = f.do("GET", "/api/v1/cluster/external-registries", nil)
	if code != 200 || len(out["items"].([]any)) != before+1 {
		t.Fatalf("after: %d %v", code, out)
	}
	code, out = f.do("GET", "/api/v1/t/shop/external-registries", nil)
	found := false
	for _, it := range out["items"].([]any) {
		m := it.(map[string]any)
		if m["id"] == "mirror" && m["cluster"] == true {
			found = true
		}
	}
	if code != 200 || !found {
		t.Fatalf("tenant page: %d %v", code, out)
	}
	if code, out := f.do("DELETE", "/api/v1/cluster/external-registries/mirror", map[string]any{"opId": "dab2c3d4-0000-4000-8000-000000000002"}); opState(t, code, out) != "applied" {
		t.Fatalf("delete: %d %v", code, out)
	}
	fakeLogin(t, f, "alice")
	if code, _ := f.do("GET", "/api/v1/cluster/external-registries", nil); code != 403 {
		t.Fatalf("tenant member: %d", code)
	}
}
