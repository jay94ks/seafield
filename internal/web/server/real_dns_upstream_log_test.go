// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"testing"
	"time"
)

// The nodes' upstream DNS status and failure records read through the web
// on real sfcd: the cluster view needs a cluster reader, a tenant member
// reads only its tenant, every node answers, and bad filters are refused
// before sfcd.
func TestRealServerDNSUpstreamLog(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	c.Change(0, "shop", "create-tenant", 0, map[string]any{"ID": "shop"})
	alice, _ := realMembers(t, c)
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	code, out := f.do("GET", "/api/v1/dns-upstreams/status", nil)
	if nodes, _ := out["nodes"].([]any); code != 200 || len(nodes) != 1 || len(out["missing"].([]any)) != 0 {
		t.Fatalf("cluster status: %d %v", code, out)
	}
	code, out = f.do("GET", "/api/v1/dns-upstreams/failures?kind=timeout&since=2026-01-01T00:00:00Z", nil)
	if counts, _ := out["counts"].(map[string]any); code != 200 || len(out["items"].([]any)) != 0 || counts["timeout"] != float64(0) || len(counts) != 5 || counts["egress-cache"] != float64(0) {
		t.Fatalf("cluster failures: %d %v", code, out)
	}
	for _, bad := range []string{"?kind=slow", "?app=api", "?limit=500", "?since=yesterday", "?after=x"} {
		if code, out := f.do("GET", "/api/v1/dns-upstreams/failures"+bad, nil); code != 422 {
			t.Fatalf("failures%s: %d %v", bad, code, out)
		}
	}
	if code, out := f.do("GET", "/api/v1/dns-upstreams/status?node=nobody", nil); code < 400 {
		t.Fatalf("unknown node: %d %v", code, out)
	}

	if code, out := f.do("POST", "/api/v1/auth/logout", nil); code != 204 && code != 200 {
		t.Fatalf("logout: %d %v", code, out)
	}
	if code, out := keyLogin(f, "alice", alice.Private); code != 200 {
		t.Fatalf("alice login: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/dns-upstreams/status", nil); code != 403 {
		t.Fatalf("alice cluster status: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/dns-upstreams/failures", nil); code != 403 {
		t.Fatalf("alice cluster failures: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/dns-upstreams/status?tenant=shop", nil); code != 200 || len(out["nodes"].([]any)) != 1 {
		t.Fatalf("alice shop status: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/dns-upstreams/failures?tenant=shop&app=api", nil); code != 200 {
		t.Fatalf("alice shop failures: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/dns-upstreams/failures?tenant=blog", nil); code != 403 {
		t.Fatalf("alice other tenant: %d %v", code, out)
	}
}
