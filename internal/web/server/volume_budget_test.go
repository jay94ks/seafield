// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// A sized data store on a node without a volume budget is refused before
// signing with the reason (sfcd would only fail the condition).
func TestVolumeCreateBudget(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	body := map[string]any{"opId": "dbb2c3d4-0000-4000-8000-000000000001", "kind": "managed", "name": "media", "app": "web", "node": "node-a", "uid": 1000, "gid": 1000, "capacityBytes": 1 << 20}
	if code, out := f.do("POST", "/api/v1/t/shop/volumes", body); code != 422 || errCode(out) != "VOLUME_LIMIT_MISSING" {
		t.Fatalf("sized without a budget: %d %v", code, out)
	}
	delete(body, "capacityBytes")
	if code, out := f.do("POST", "/api/v1/t/shop/volumes", body); code == 422 {
		t.Fatalf("unsized without a budget: %d %v", code, out)
	}
}
