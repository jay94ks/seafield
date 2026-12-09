// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

func TestFirewallPresets(t *testing.T) {
	f := newFixture(t)
	f.login()
	path := "/api/v1/me/firewall-presets"
	code, out := f.do("GET", path, nil)
	if code != 200 || out["revision"].(float64) != 0 || len(out["presets"].([]any)) != 0 || out["maxPresets"].(float64) != 32 {
		t.Fatalf("empty: %d %v", code, out)
	}
	ssh := map[string]any{"action": "allow", "proto": "tcp", "ports": "22", "from": []string{"192.168.1.0/24"}}
	web := map[string]any{"action": "allow", "proto": "tcp", "ports": "443", "required": true}
	code, out = f.do("POST", path, map[string]any{"revision": 0, "add": []any{
		map[string]any{"name": "집 SSH", "rules": []any{ssh}},
		map[string]any{"name": "웹", "rules": []any{web}},
	}})
	if code != 200 || out["revision"].(float64) != 1 || len(out["added"].([]any)) != 2 {
		t.Fatalf("add: %d %v", code, out)
	}
	p := out["presets"].([]any)[0].(map[string]any)
	rules := p["rules"].([]any)
	if p["id"] != "p1" || p["name"] != "집 SSH" || len(rules) != 1 || rules[0].(map[string]any)["id"] != "c1" || p["revision"].(float64) != 1 || p["updatedAt"] == "" {
		t.Fatalf("preset: %v", p)
	}

	// a stale revision, a duplicate name, a bad rule, a missing preset
	for _, c := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"revision": 0, "delete": []string{"p1"}}, 409},
		{map[string]any{"revision": 1, "add": []any{map[string]any{"name": "웹"}}}, 422},
		{map[string]any{"revision": 1, "add": []any{map[string]any{"name": "x", "rules": []any{map[string]any{"action": "allow", "proto": "tcp"}}}}}, 422},
		{map[string]any{"revision": 1, "add": []any{map[string]any{"name": "x", "rules": []any{ssh, ssh}}}}, 422},
		{map[string]any{"revision": 1, "delete": []string{"p9"}}, 422},
		{map[string]any{"revision": 1, "update": []any{map[string]any{"id": "p1"}}}, 422},
		{map[string]any{"revision": 1, "add": []any{map[string]any{"name": " x"}}}, 422},
		{map[string]any{"revision": 1}, 422},
	} {
		if code, out := f.do("POST", path, c.body); code != c.code {
			t.Fatalf("%v: %d %v", c.body, code, out)
		}
	}

	// a rule delta and a rename inside one preset; the other keeps its revision
	code, out = f.do("POST", path, map[string]any{"revision": 1, "update": []any{map[string]any{
		"id": "p1", "name": "집", "add": []any{map[string]any{"action": "allow", "proto": "icmp"}}, "delete": []string{"c1"},
	}}})
	if code != 200 || out["revision"].(float64) != 2 {
		t.Fatalf("update: %d %v", code, out)
	}
	ps := out["presets"].([]any)
	p, other := ps[0].(map[string]any), ps[1].(map[string]any)
	rules = p["rules"].([]any)
	if p["name"] != "집" || len(rules) != 1 || rules[0].(map[string]any)["proto"] != "icmp" || rules[0].(map[string]any)["id"] != "c2" || p["revision"].(float64) != 2 || other["revision"].(float64) != 1 {
		t.Fatalf("updated: %v", ps)
	}

	// delete both; the revision keeps going
	if code, out = f.do("POST", path, map[string]any{"revision": 2, "delete": []string{"p1", "p2"}}); code != 200 || out["revision"].(float64) != 3 || len(out["presets"].([]any)) != 0 {
		t.Fatalf("delete: %d %v", code, out)
	}
	if code, out = f.do("GET", path, nil); code != 200 || out["revision"].(float64) != 3 {
		t.Fatalf("after delete: %d %v", code, out)
	}
	if code, out = f.do("POST", path, map[string]any{"revision": 3, "add": []any{map[string]any{"name": "새것"}}}); code != 200 || out["presets"].([]any)[0].(map[string]any)["id"] != "p3" {
		t.Fatalf("ids do not come back: %d %v", code, out)
	}
}
