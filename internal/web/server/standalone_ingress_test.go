// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"testing"
)

// A standalone container's routes change by delta: an added id applies
// without recreating the container, adding it again or removing an
// unknown id is refused with sfcd's code, and a stale revision conflicts.
func TestStandaloneIngressDelta(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	_, list := f.do("GET", "/api/v1/t/shop/standalone", nil)
	var name string
	for _, x := range list["items"].([]any) {
		if row := x.(map[string]any); row["lifetime"] == "fixed" {
			name = row["name"].(string)
			break
		}
	}
	if name == "" {
		t.Fatalf("no fixed standalone: %v", list)
	}
	get := func() map[string]any {
		_, out := f.do("GET", "/api/v1/t/shop/standalone/"+name, nil)
		return out["item"].(map[string]any)
	}
	before := get()
	if before["routes"] == nil || before["workloadRevision"] == nil {
		t.Fatalf("detail: %v", before)
	}
	n := 0
	patch := func(body map[string]any) (int, map[string]any) {
		n++
		body["opId"] = fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
		return f.do("PATCH", "/api/v1/t/shop/standalone/"+name+"/ingress", body)
	}
	route := map[string]any{"id": "web", "node": before["node"], "host": "box.shop.example.com", "port": 8080}
	code, out := patch(map[string]any{"add": []any{route}})
	op, _ := out["op"].(map[string]any)
	if code != 200 || op["state"] != "applied" {
		t.Fatalf("add: %d %v", code, out)
	}
	after := get()
	if after["generation"] != before["generation"] {
		t.Fatalf("container recreated: %v → %v", before["generation"], after["generation"])
	}
	if code, out := patch(map[string]any{"add": []any{route}}); code != 422 || out["error"].(map[string]any)["inputCode"] != "INGRESS_ROUTE_EXISTS" {
		t.Fatalf("add again: %d %v", code, out)
	}
	if code, out := patch(map[string]any{"remove": []any{"nope"}}); code != 422 || out["error"].(map[string]any)["inputCode"] != "INGRESS_ROUTE_UNKNOWN" {
		t.Fatalf("remove unknown: %d %v", code, out)
	}
	if code, out := patch(map[string]any{"remove": []any{"web"}, "expected": 1}); code != 409 {
		t.Fatalf("stale: %d %v", code, out)
	}
	if code, out := patch(map[string]any{"remove": []any{"web"}}); code != 200 || out["op"].(map[string]any)["state"] != "applied" {
		t.Fatalf("remove: %d %v", code, out)
	}
	if code, _ := patch(map[string]any{}); code != 422 {
		t.Fatalf("empty: %d", code)
	}
}
