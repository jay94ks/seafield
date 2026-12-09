// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"testing"
	"time"
)

// Per-node ingress slot holds on the fake: stop with an expiry, the list
// per node and for every node, resume, and the refusals.
func TestIngressHolds(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	until := time.Now().Add(time.Hour).Unix()
	code, out := f.do("POST", "/api/v1/nodes/node-b/ingress-holds", map[string]any{"slot": "shop-web", "hold": true, "until": until, "reason": "점검"})
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 1 {
		t.Fatalf("hold: %d %v", code, out)
	}
	if h := items[0].(map[string]any); h["node"] != "node-b" || h["slot"] != "shop-web" || h["until"] != float64(until) || h["reason"] != "점검" || h["by"] == "" {
		t.Fatalf("hold row: %v", h)
	}
	code, out = f.do("GET", "/api/v1/ingress/holds", nil)
	items, _ = out["items"].([]any)
	nodes, _ := out["nodes"].([]any)
	if code != 200 || len(items) != 1 || len(nodes) != 3 || len(out["states"].([]any)) != 1 {
		t.Fatalf("all nodes: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/ingress/holds?node=node-a", nil); code != 200 || len(out["items"].([]any)) != 0 || len(out["nodes"].([]any)) != 1 {
		t.Fatalf("node-a: %d %v", code, out)
	}
	for _, bad := range []map[string]any{
		{"slot": "shop-web", "hold": true},
		{"slot": "shop-web", "hold": true, "until": time.Now().Add(48 * time.Hour).Unix()},
		{"slot": "shop-web", "hold": false, "until": until},
		{"slot": "shop-web"},
		{"hold": false},
	} {
		if code, out := f.do("POST", "/api/v1/nodes/node-b/ingress-holds", bad); code != 422 {
			t.Fatalf("%v: %d %v", bad, code, out)
		}
	}
	if code, out := f.do("POST", "/api/v1/nodes/node-b/ingress-holds", map[string]any{"slot": "shop-web", "hold": false}); code != 200 || len(out["items"].([]any)) != 0 {
		t.Fatalf("resume: %d %v", code, out)
	}
	fakeLogin(t, f, "alice")
	if code, out := f.do("POST", "/api/v1/nodes/node-b/ingress-holds", map[string]any{"slot": "shop-web", "hold": true, "until": until}); code != 403 || errCode(out) != "INGRESS_NOT_OWNER" {
		t.Fatalf("alice: %d %v", code, out)
	}
}

// On real sfcd: a node's list answers, and a hold on a node whose ingress
// does not run here (the test cluster has none) is 503.
func TestRealServerIngressHolds(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	// The node lists once its member entry is Active: the leader publishes
	// the configuration on an event after replay is ready, not on a tick.
	var code int
	var out map[string]any
	c.Wait("node-0 listed", func() bool {
		code, out = f.do("GET", "/api/v1/ingress/holds", nil)
		nodes, _ := out["nodes"].([]any)
		return code == 200 && len(nodes) == 1
	})
	nodes, _ := out["nodes"].([]any)
	if code != 200 || len(nodes) != 1 || nodes[0].(map[string]any)["node"] != "node-0" || len(out["items"].([]any)) != 0 {
		t.Fatalf("list: %d %v", code, out)
	}
	code, out = f.do("POST", "/api/v1/nodes/node-0/ingress-holds", map[string]any{"slot": "nope", "hold": true, "until": time.Now().Add(time.Hour).Unix()})
	if code != 503 || errCode(out) != "INGRESS_HOLD_UNAVAILABLE" {
		t.Fatalf("no ingress: %d %v", code, out)
	}
}
