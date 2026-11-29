// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

func TestOwnedVPSScreenStaysApart(t *testing.T) {
	f, _ := newFakeFixture(t)
	op := opSeq("ab12cdef")
	fakeLogin(t, f, "alice")
	if code, _ := f.do("GET", "/api/v1/system/owned-vps", nil); code != 403 {
		t.Fatalf("alice reads owned VPS: %d", code)
	}
	fakeLogin(t, f, "admin")
	code, out := f.do("GET", "/api/v1/system/owned-vps", nil)
	if code != 200 || len(out["accounts"].([]any)) != 0 || len(out["servers"].([]any)) != 0 {
		t.Fatalf("empty owned screen: %d %v", code, out)
	}

	if code, _ := f.do("POST", "/api/v1/system/providers", map[string]any{"opId": op(), "name": "home", "vendor": "hostinger", "features": []string{"vps-managed"}, "token": "T-1"}); code != 422 {
		t.Fatalf("managed feature on an owned vendor: %d", code)
	}
	if code, out := f.do("POST", "/api/v1/system/providers", map[string]any{"opId": op(), "name": "home", "vendor": "hostinger", "features": []string{"vps-owned"}, "token": "TOKEN-9876"}); opState(t, code, out) != "applied" {
		t.Fatalf("add owned account: %d %v", code, out)
	}
	_, out = f.do("GET", "/api/v1/system/owned-vps", nil)
	if a := out["accounts"].([]any); len(a) != 1 || a[0].(map[string]any)["keyHint"] != "9876" {
		t.Fatalf("owned accounts: %v", out)
	}
	if _, managed := f.do("GET", "/api/v1/system/vps", nil); len(managed["accounts"].([]any)) != 1 { // the fixture's managed "main"
		t.Fatalf("owned account shown on the managed screen: %v", managed["accounts"])
	}

	if code, _ := f.do("POST", "/api/v1/system/owned-vps/servers", map[string]any{"opId": op(), "name": "edge-1", "account": "home", "instanceId": "101", "install": "ssh", "voter": true}); code != 422 {
		t.Fatalf("ssh voter: %d", code)
	}
	if code, out := f.do("POST", "/api/v1/system/owned-vps/servers", map[string]any{"opId": op(), "name": "edge-1", "account": "home", "instanceId": "101", "install": "manual", "port": 7443}); opState(t, code, out) != "applied" {
		t.Fatalf("attach: %d %v", code, out)
	}
	_, out = f.do("GET", "/api/v1/system/owned-vps", nil)
	s := out["servers"].([]any)
	if len(s) != 1 || s[0].(map[string]any)["phase"] != "installing" || s[0].(map[string]any)["protect"] != "exclude" {
		t.Fatalf("attached: %v", s)
	}
	if steps, _ := out["installSteps"].(map[string]any); steps["edge-1"] != float64(1) {
		t.Fatalf("install steps: %v", out["installSteps"])
	}
	if code, _ := f.do("DELETE", "/api/v1/system/providers/home", map[string]any{"opId": op()}); code != 409 {
		t.Fatalf("remove account in use: %d", code)
	}
	if code, out := f.do("PATCH", "/api/v1/system/owned-vps/servers/edge-1", map[string]any{"opId": op(), "protect": "low-weight"}); opState(t, code, out) != "applied" {
		t.Fatalf("set: %d %v", code, out)
	}
	if code, out := f.do("DELETE", "/api/v1/system/owned-vps/servers/edge-1", map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("detach: %d %v", code, out)
	}
	if code, out := f.do("DELETE", "/api/v1/system/providers/home", map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("remove account: %d %v", code, out)
	}
}

// The attach picker lists the account's VMs and marks the attached ones.
func TestOwnedVPSInstancePicker(t *testing.T) {
	f, fake := newFakeFixture(t)
	op := opSeq("ab16cdef")
	fakeLogin(t, f, "admin")
	if code, out := f.do("POST", "/api/v1/system/providers", map[string]any{"opId": op(), "name": "home", "vendor": "hostinger", "features": []string{"vps-owned"}, "token": "TOKEN-1234"}); opState(t, code, out) != "applied" {
		t.Fatalf("add account: %d %v", code, out)
	}
	if code, _ := f.do("GET", "/api/v1/system/owned-vps/accounts/nope/instances", nil); code != 404 {
		t.Fatalf("unknown account: %d", code)
	}
	if code, _ := f.do("GET", "/api/v1/system/owned-vps/accounts/home/instances", nil); code != 503 {
		t.Fatalf("vendor unavailable: %d", code)
	}
	fake.SetOwnedInstances("home", []control.OwnedVPSInstance{
		{ID: "101", Plan: "KVM 1", Zone: "us", PublicIP: "203.0.113.11", Image: "Ubuntu 24.04", Status: "active", ExpiresAt: 1_800_000_000},
		{ID: "102", Plan: "KVM 2", Zone: "nl", PublicIP: "203.0.113.12", Image: "Ubuntu 24.04", Status: "off"},
	})
	if code, out := f.do("POST", "/api/v1/system/owned-vps/servers", map[string]any{"opId": op(), "name": "edge-1", "account": "home", "instanceId": "101", "install": "manual", "port": 7443}); opState(t, code, out) != "applied" {
		t.Fatalf("attach: %d %v", code, out)
	}
	code, out := f.do("GET", "/api/v1/system/owned-vps/accounts/home/instances", nil)
	list, _ := out["instances"].([]any)
	if code != 200 || len(list) != 2 {
		t.Fatalf("instances: %d %v", code, out)
	}
	first, second := list[0].(map[string]any), list[1].(map[string]any)
	if first["attached"] != "edge-1" || first["plan"] != "KVM 1" || first["publicIP"] != "203.0.113.11" || second["attached"] != nil || second["status"] != "off" {
		t.Fatalf("picker rows: %v", list)
	}
	fakeLogin(t, f, "alice")
	if code, _ := f.do("GET", "/api/v1/system/owned-vps/accounts/home/instances", nil); code != 403 {
		t.Fatalf("alice lists instances: %d", code)
	}
}

func TestOwnedInstallStep(t *testing.T) {
	inv := &membership.Invitation{}
	for want, v := range map[int]control.OwnedVPS{
		0: {Phase: control.OwnedFailed, PublicIP: "203.0.113.1"},
		1: {Phase: control.OwnedInstalling},
		2: {Phase: control.OwnedInstalling, PublicIP: "203.0.113.1"},
		3: {Phase: control.OwnedInstalling, PublicIP: "203.0.113.1", Invitation: inv},
		4: {Phase: control.OwnedRunning, PublicIP: "203.0.113.1", Invitation: inv},
	} {
		if got := ownedInstallStep(v); got != want {
			t.Errorf("step %+v = %d, want %d", v, got, want)
		}
	}
}

// The screen offers the external hosts the cluster serves for the install
// command; a local-only route is not one.
func TestOwnedVPSEnrollHosts(t *testing.T) {
	f, fake := newFakeFixture(t)
	op := opSeq("ab17cdef")
	fakeLogin(t, f, "admin")
	_, out := f.do("GET", "/api/v1/system/owned-vps", nil)
	if h, ok := out["enrollHosts"].([]any); !ok || len(h) != 0 {
		t.Fatalf("no routes: %#v", out["enrollHosts"])
	}
	// A failed ingress read still gives an empty list, not null.
	fake.FailNext("ingresses", sfc.CodeUnavailable)
	code, out := f.do("GET", "/api/v1/system/owned-vps", nil)
	if h, ok := out["enrollHosts"].([]any); code != 200 || !ok || len(h) != 0 {
		t.Fatalf("ingress read failed: %d %#v", code, out["enrollHosts"])
	}
	if code, out := f.do("PUT", "/api/v1/cluster-apps/web/routes", map[string]any{"opId": op(), "file": webRouteFile}); opState(t, code, out) != "applied" {
		t.Fatalf("put local: %d %v", code, out)
	}
	_, out = f.do("GET", "/api/v1/system/owned-vps", nil)
	if h, _ := out["enrollHosts"].([]any); len(h) != 0 {
		t.Fatalf("local route offered: %v", out["enrollHosts"])
	}
	file := strings.Replace(webRouteFile, "gateway: local", "gateway: external", 1)
	if code, out := f.do("PUT", "/api/v1/cluster-apps/web/routes", map[string]any{"opId": op(), "expected": 1, "file": file}); opState(t, code, out) != "applied" {
		t.Fatalf("put external: %d %v", code, out)
	}
	_, out = f.do("GET", "/api/v1/system/owned-vps", nil)
	if h, _ := out["enrollHosts"].([]any); len(h) != 1 || h[0] != "sfc.example.com" {
		t.Fatalf("external route: %v", out["enrollHosts"])
	}
}
