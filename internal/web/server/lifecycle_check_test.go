// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/jay94ks/seafield/internal/userauth/api"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// The check runs in the web: a good script is ok, a syntax error comes
// back with its line and column, a missing default export without one.
func TestLifecycleCheck(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	check := func(src string) map[string]any {
		t.Helper()
		code, out := f.do("POST", "/api/v1/t/shop/lifecycles/check", map[string]any{"source": src})
		if code != 200 {
			t.Fatalf("check: %d %v", code, out)
		}
		return out
	}
	if out := check(testCheckSource); out["ok"] != true || len(out["diagnostics"].([]any)) != 0 {
		t.Fatalf("good: %v", out)
	}
	out := check("export default async function check(req, probe) {\n  return {;\n}\n")
	d := out["diagnostics"].([]any)
	if out["ok"] != false || len(d) != 1 || d[0].(map[string]any)["line"].(float64) < 1 || d[0].(map[string]any)["message"] == "" {
		t.Fatalf("syntax: %v", out)
	}
	if out := check("function check() {}\n"); out["ok"] != false {
		t.Fatalf("no default export: %v", out)
	}
	if code, out := f.do("POST", "/api/v1/t/nope/lifecycles/check", map[string]any{"source": testCheckSource}); code != 403 && code != 404 {
		t.Fatalf("other tenant: %d %v", code, out)
	}
}

// A trial: refused before sending when the source fails the put-time check
// or the phase is unknown, lifecycle-disabled without a policy, then the
// run's result as sfcd reports it.
func TestLifecycleTrial(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	trial := func(body map[string]any) (int, map[string]any) {
		return f.do("POST", "/api/v1/t/payments/lifecycles/trial", body)
	}
	body := map[string]any{"source": testCheckSource, "app": "api", "service": "web", "phase": "readiness"}
	if code, out := trial(map[string]any{"source": testCheckSource, "app": "api", "service": "web", "phase": "boot"}); code != 422 {
		t.Fatalf("bad phase: %d %v", code, out)
	}
	if code, out := trial(map[string]any{"source": "export default async function check() {\n  return {;\n}\n", "app": "api", "service": "web", "phase": "readiness"}); code != 422 || errCode(out) != "LIFECYCLE_SOURCE_INVALID" {
		t.Fatalf("bad source: %d %v", code, out)
	}
	if code, out := trial(body); code != 200 || out["status"] != "unknown" || out["reason"] != "lifecycle-disabled" {
		t.Fatalf("no policy: %d %v", code, out)
	}
	if code, out := f.do("PUT", "/api/v1/t/payments/lifecycle-policy", map[string]any{"opId": "d9b2c3d4-0000-4000-8000-000000000001"}); opState(t, code, out) != "applied" {
		t.Fatalf("policy: %d %v", code, out)
	}
	if code, out := trial(body); code != 200 || out["status"] != "pass" || out["node"] != "node-a" || out["instance"] != "1" {
		t.Fatalf("pass: %d %v", code, out)
	}
	fake.SetLifecycleTrial(&api.LifecycleTrialResult{Status: contract.Fail, Reason: "probe-failed", Node: "node-b", Instance: "2", DurationMS: 40, Console: "503", ConsoleTruncated: true})
	if code, out := trial(body); code != 200 || out["status"] != "fail" || out["console"] != "503" || out["consoleTruncated"] != true || out["durationMS"] != 40.0 {
		t.Fatalf("fail: %d %v", code, out)
	}
}
