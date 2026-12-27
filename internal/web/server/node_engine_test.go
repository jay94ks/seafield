// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

func TestNodeEngineIsReadByAdministratorsOnly(t *testing.T) {
	f, _ := newFakeFixture(t)
	if code, _ := f.do("GET", "/api/v1/nodes/node-a/engine", nil); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "admin", "method": "password"})
	if code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "admin"}); code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
	code, out := f.do("GET", "/api/v1/nodes/node-a/engine", nil)
	containers, _ := out["containers"].([]any)
	if code != 200 || out["name"] != "node-a" || len(containers) != 1 || out["disk"] != nil {
		t.Fatalf("engine: %d %v", code, out)
	}
	if code, out = f.do("GET", "/api/v1/nodes/node-a/engine?disk=1", nil); code != 200 || out["disk"] == nil {
		t.Fatalf("disk: %d %v", code, out)
	}
}

func TestNodeEngineIsChangedByAdministratorsOnly(t *testing.T) {
	f, _ := newFakeFixture(t)
	path := "/api/v1/nodes/node-a/engine"
	if code, _ := f.do("POST", path, map[string]any{"action": "plan"}); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "admin", "method": "password"})
	if code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "admin"}); code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
	if code, out := f.do("POST", path, map[string]any{"action": "plan"}); code != 200 || out["sessions"] != float64(1) {
		t.Fatalf("plan: %d %v", code, out)
	}
	if code, out := f.do("POST", path, map[string]any{"action": "save", "build": true}); code != 422 {
		t.Fatalf("save without the digest: %d %v", code, out)
	}
	_, read := f.do("GET", path, nil)
	if code, out := f.do("POST", path, map[string]any{"action": "save", "digest": read["fileDigest"], "build": true}); code != 200 || out["code"] != nil {
		t.Fatalf("save: %d %v", code, out)
	}
}
