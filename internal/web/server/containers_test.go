// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// The tenant container list joins the standalone containers and the app
// tasks: standalone rows first with their lifetime kind, app rows carry
// their app and service, and a standalone is never listed again as an app.
func TestTenantContainersJoinStandaloneAndApps(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	code, out := f.do("GET", "/api/v1/t/shop/containers?all=1", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) == 0 {
		t.Fatalf("list: %d %v", code, out)
	}
	kinds := map[string]int{}
	seenApp := false
	standalone := map[string]bool{}
	for _, it := range items {
		row := it.(map[string]any)
		kind := row["kind"].(string)
		kinds[kind]++
		switch kind {
		case "standalone-fixed", "standalone-temp":
			if seenApp {
				t.Fatalf("standalone after app rows: %v", items)
			}
			standalone[row["name"].(string)] = true
			if kind == "standalone-temp" && row["expiresAt"] == nil {
				t.Fatalf("temp without expiry: %v", row)
			}
		case "app":
			seenApp = true
			if row["app"] == "" || row["service"] == "" || standalone[row["app"].(string)] {
				t.Fatalf("app row: %v", row)
			}
		default:
			t.Fatalf("kind: %v", row)
		}
	}
	if kinds["standalone-fixed"] == 0 || kinds["standalone-temp"] == 0 || kinds["app"] == 0 {
		t.Fatalf("kinds: %v (%v)", kinds, items)
	}
}
