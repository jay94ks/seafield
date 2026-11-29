// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
)

// The registry ingress card: the row carries the mapping, its own
// revision and the starting limits; PUT fills empty limit fields from
// them, checks the ingress caps before signing and leaves the registry's
// revision alone; DELETE turns the mapping off.
func TestRegistryIngress(t *testing.T) {
	f, _ := newFakeFixture(t)
	n := 0
	op := func() string { n++; return fmt.Sprintf("ab12c3d4-0000-4000-8000-1%011d", n) }
	row := func() map[string]any {
		code, out := f.do("GET", "/api/v1/t/shop/registries", nil)
		if code != 200 {
			t.Fatalf("list: %d %v", code, out)
		}
		for _, it := range out["items"].([]any) {
			if r := it.(map[string]any); r["id"] == "builtin" {
				return r
			}
		}
		t.Fatal("no builtin registry")
		return nil
	}
	fakeLogin(t, f, "admin")
	r := row()
	d := r["ingressDefaults"].(map[string]any)
	if r["ingress"] != nil || r["ingressRevision"] != float64(0) || d["blobLimits"].(map[string]any)["timeoutMS"] != float64(6*60*60*1000) || d["limits"].(map[string]any)["requests"] != float64(0) {
		t.Fatalf("first row: %v", r)
	}
	rev := r["revision"]
	url := "/api/v1/t/shop/registries/builtin/ingress"
	for _, bad := range []map[string]any{
		{"node": "node-b"},
		{"node": "node-b", "gateway": "public"},
		{"node": "node-b", "gateway": "external", "limits": map[string]any{"idleMS": 500}},
		{"node": "node-b", "gateway": "external", "blobLimits": map[string]any{"responseMS": 120000, "idleMS": 60000}},
		{"node": "node-b", "gateway": "external", "limits": map[string]any{"requests": 2000}},
	} {
		bad["opId"] = op()
		if code, out := f.do("PUT", url, bad); code != 422 {
			t.Fatalf("%v: %d %v", bad, code, out)
		}
	}
	if code, out := f.do("DELETE", url, map[string]any{"opId": op()}); code != 409 {
		t.Fatalf("clear none: %d %v", code, out)
	}
	body := map[string]any{"opId": op(), "node": "node-b", "gateway": "external", "limits": map[string]any{"requests": 16}}
	if code, out := f.do("PUT", url, body); opState(t, code, out) != "applied" {
		t.Fatalf("set: %d %v", code, out)
	}
	r = row()
	in, _ := r["ingress"].(map[string]any)
	if in == nil || in["gateway"] != "external" || in["node"] != "node-b" || r["ingressRevision"] != float64(1) || r["revision"] != rev {
		t.Fatalf("set row: %v", r)
	}
	if l := in["limits"].(map[string]any); l["requests"] != float64(16) || l["timeoutMS"] != float64(30000) {
		t.Fatalf("limits filled from the defaults: %v", in)
	}
	// the card's live read: the mapping, no route observed yet in the fake
	if code, live := f.do("GET", url, nil); code != 200 || live["ingress"].(map[string]any)["node"] != "node-b" || live["ingressRevision"] != float64(1) || live["route"] != nil || len(live["errors"].([]any)) != 0 {
		t.Fatalf("live: %d %v", code, live)
	}
	body["opId"] = op()
	if code, out := f.do("PUT", url, body); code != 422 {
		t.Fatalf("same again: %d %v", code, out)
	}
	if code, out := f.do("PUT", url, map[string]any{"opId": op(), "node": "node-b", "gateway": "local", "expected": 7}); opState(t, code, out) != "failed" {
		t.Fatalf("stale: %d %v", code, out)
	}
	if code, out := f.do("PUT", url, map[string]any{"opId": op(), "node": "nowhere", "gateway": "local"}); opState(t, code, out) != "failed" {
		t.Fatalf("unknown node: %d %v", code, out)
	}
	if code, out := f.do("DELETE", url, map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("clear: %d %v", code, out)
	}
	if r = row(); r["ingress"] != nil || r["ingressRevision"] != float64(2) {
		t.Fatalf("cleared: %v", r)
	}
}

func TestTLSPortsListOnlyTLSListeners(t *testing.T) {
	g := ingress.Gateway{Listeners: []ingress.Listener{{ID: "a", Address: "0.0.0.0:443", TLS: true}, {ID: "b", Address: "0.0.0.0:80"}, {ID: "c", Address: "[::]:443", TLS: true}, {ID: "d", Address: "0.0.0.0:8443", TLS: true}}}
	if got := tlsPorts(g); len(got) != 2 || got[0] != 443 || got[1] != 8443 {
		t.Fatalf("tlsPorts = %v", got)
	}
}
