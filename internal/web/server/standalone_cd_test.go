// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// A kept standalone's CD (progressive app) under /t/{t}/standalone/{name}/cd:
// the app CD handlers by name, the internal scope never shown.
func TestStandaloneCD(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	n := 0
	op := func() string { n++; return fmt.Sprintf("cdc5c3d4-0000-4000-8000-%012d", n) }
	if code, out := f.do("GET", "/api/v1/t/shop/standalone/shop-cron/cd", nil); code != 404 {
		t.Fatalf("no cd yet: %d %v", code, out)
	}
	fake.KeepStandaloneCD("shop", "shop-cron", "github.com/shop/cron", "main", "manual", "c0ffee1")
	cd := func() map[string]any {
		code, out := f.do("GET", "/api/v1/t/shop/standalone/shop-cron/cd", nil)
		if code != 200 || out["standalone"] != "shop-cron" || out["app"] != nil {
			t.Fatalf("cd: %d %v", code, out)
		}
		return out["cd"].(map[string]any)
	}
	c := cd()
	if c["candidate"] != "c0ffee1" || c["mode"] != "manual" {
		t.Fatalf("view: %v", c)
	}
	_, out := f.do("GET", "/api/v1/t/shop/standalone/shop-cron", nil)
	if item := out["item"].(map[string]any); item["cd"].(map[string]any)["candidate"] != "c0ffee1" {
		t.Fatalf("detail cd: %v", item)
	}
	// the hidden progressive app stays out of the apps list
	_, out = f.do("GET", "/api/v1/t/shop/apps", nil)
	for _, it := range out["items"].([]any) {
		if a := it.(map[string]any)["app"].(string); strings.Contains(a, "shop-cron") {
			t.Fatalf("progressive app listed: %v", it)
		}
	}
	if code, out := f.do("POST", "/api/v1/t/shop/standalone/shop-cron/cd/pause", map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("pause: %d %v", code, out)
	} else if o := out["op"].(map[string]any); o["target"] != "standalone/shop-cron" {
		t.Fatalf("op target: %v", o)
	}
	if c = cd(); c["paused"] != true {
		t.Fatalf("paused: %v", c)
	}
	if code, out := f.do("POST", "/api/v1/t/shop/standalone/shop-cron/cd/resume", map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("resume: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/t/shop/standalone/shop-cron/cd/sync", map[string]any{"opId": op(), "candidate": cd()["candidateDigest"]}); opState(t, code, out) != "applied" {
		t.Fatalf("sync: %d %v", code, out)
	}
	if c = cd(); c["running"] != "c0ffee1" {
		t.Fatalf("synced: %v", c)
	}
	if code, out := f.do("POST", "/api/v1/t/shop/standalone/shop-cron/cd/approvers", map[string]any{"opId": op(), "user": "bob"}); opState(t, code, out) != "applied" {
		t.Fatalf("grant: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/standalone/shop-cron/cd/approvers", nil); code != 200 || out["standalone"] != "shop-cron" || len(out["approvers"].([]any)) != 1 {
		t.Fatalf("approvers: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/standalone/shop-cron/cd/history", nil); code != 200 || len(out["items"].([]any)) == 0 {
		t.Fatalf("history: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/standalone/shop-cron/cd/changes", nil); code != 200 || out["standalone"] != "shop-cron" || out["app"] != "" {
		t.Fatalf("changes: %d %v", code, out)
	}
	// app-only CD routes are not there for a standalone
	if code, _ := f.do("PUT", "/api/v1/t/shop/standalone/shop-cron/cd/policy", map[string]any{"opId": op()}); code != 404 && code != 405 {
		t.Fatalf("policy route: %d", code)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/standalone/alice-debug/cd", nil); code != 404 || strings.Contains(fmt.Sprint(out), "progressive") {
		t.Fatalf("temp: %d %v", code, out)
	}
}

func TestLiveRefsHideProgressiveScope(t *testing.T) {
	scope := "progressive-" + strings.Repeat("ab", 24)
	refs := liveRefs(sfc.ChangeBatch{Refs: []control.WatchRef{
		{WatchKey: control.WatchKey{Kind: "app", Tenant: "shop", Name: scope}},
		{WatchKey: control.WatchKey{Kind: "app", Tenant: "shop", Name: "progressive-web"}},
	}})
	if refs[0] != (liveRef{Kind: "standalone", Tenant: "shop"}) || refs[1].Kind != "app" || refs[1].Name != "progressive-web" {
		t.Fatalf("refs: %v", refs)
	}
}
