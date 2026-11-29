// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
)

// The cluster display name: every login reads it in the session view, only
// a system administrator sets it with the revision read, and "" clears it.
func TestClusterDisplayName(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	_, sess := f.do("GET", "/api/v1/auth/session", nil)
	cl := sess["cluster"].(map[string]any)
	if len(cl["id"].(string)) != 64 || cl["displayName"] != nil || cl["revision"].(float64) != 0 {
		t.Fatalf("session cluster: %v", cl)
	}
	if code, out := f.do("PUT", "/api/v1/system/cluster-name", map[string]any{"displayName": "집 클러스터", "expected": 0}); code != 403 {
		t.Fatalf("non-admin: %d %v", code, out)
	}

	// A second login on the same server, with its own cookies.
	a := *f
	a.hc = &http.Client{Transport: f.hc.Transport}
	a.hc.Jar, _ = cookiejar.New(nil)
	fakeLogin(t, &a, "admin")
	for _, bad := range []string{strings.Repeat("가", 41), "a\nb", "tab\there"} {
		if code, out := a.do("PUT", "/api/v1/system/cluster-name", map[string]any{"displayName": bad, "expected": 0}); code != 422 {
			t.Fatalf("%q: %d %v", bad, code, out)
		}
	}
	code, out := a.do("PUT", "/api/v1/system/cluster-name", map[string]any{"displayName": "  집 클러스터 ", "expected": 0})
	if code != 200 || out["displayName"] != "집 클러스터" || out["revision"].(float64) != 1 || out["updatedBy"] != "admin" {
		t.Fatalf("set: %d %v", code, out)
	}
	if code, out := a.do("PUT", "/api/v1/system/cluster-name", map[string]any{"displayName": "x", "expected": 0}); code != 409 {
		t.Fatalf("stale: %d %v", code, out)
	}
	_, sess = f.do("GET", "/api/v1/auth/session", nil)
	if cl := sess["cluster"].(map[string]any); cl["displayName"] != "집 클러스터" || cl["revision"].(float64) != 1 {
		t.Fatalf("alice sees: %v", cl)
	}
	code, out = a.do("PUT", "/api/v1/system/cluster-name", map[string]any{"displayName": "", "expected": 1})
	if code != 200 || out["displayName"] != nil || out["revision"].(float64) != 2 {
		t.Fatalf("clear: %d %v", code, out)
	}
}
