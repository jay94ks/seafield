// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// A storage root the node cannot use: the space read gives the node's
// problem code instead of sizes.
func TestStorageSpaceProblem(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	fake.SetStorageProblem("node-c", "hdd", "path-missing")
	code, out := f.do("GET", "/api/v1/nodes/node-c/storage/hdd/space", nil)
	p, _ := out["problem"].(map[string]any)
	if code != 200 || p == nil || p["code"] != "path-missing" || p["at"] == "" || out["total"] != float64(0) {
		t.Fatalf("problem: %d %v", code, out)
	}
}
