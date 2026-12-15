// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

func TestNodeDirsListsOneLevelForAdministratorsOnly(t *testing.T) {
	f, _ := newFakeFixture(t)
	if code, _ := f.do("GET", "/api/v1/nodes/node-a/dirs?path=/mnt", nil); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "admin", "method": "password"})
	if code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "admin"}); code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
	code, out := f.do("GET", "/api/v1/nodes/node-a/dirs?path=/mnt", nil)
	dirs, _ := out["dirs"].([]any)
	if code != 200 || len(dirs) != 2 || dirs[0].(map[string]any)["name"] != "data" || dirs[1].(map[string]any)["name"] != "disk2" {
		t.Fatalf("dirs: %d %v", code, out)
	}
	for _, c := range []struct {
		url  string
		code int
	}{
		{"/api/v1/nodes/node-a/dirs", 400},                  // path is required
		{"/api/v1/nodes/node-a/dirs?path=rel", 422},         // not absolute
		{"/api/v1/nodes/node-a/dirs?path=/mnt/../etc", 422}, // not clean
		{"/api/v1/nodes/node-a/dirs?path=/proc", 422},       // hidden tree
		{"/api/v1/nodes/node-a/dirs?path=/nope", 404},       // no such folder
		{"/api/v1/nodes/node-z/dirs?path=/mnt", 503},        // a server that cannot answer
	} {
		if code, out := f.do("GET", c.url, nil); code != c.code {
			t.Fatalf("%s: %d %v want %d", c.url, code, out, c.code)
		}
	}
}
