// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// The exits of the three tries after a server restart do not count as
// exits; the hand-over opens one incident and, with incident response off
// too, an operations alert that reaches the app's managers.
func TestStartGaveUp(t *testing.T) {
	for _, level := range []string{"off", "suggest"} {
		t.Run(level, func(t *testing.T) {
			f, fake, clock := incidentFixture(t)
			fakeLogin(t, f, "admin")
			makeAutomation(t, f, "sfc-autofix", "a1b2c3d4-0000-4000-8000-0000000000d1", true, true)
			if level != "off" {
				put := map[string]any{"revision": 0, "level": level, "ratePerHour": 5, "approvers": map[string]any{"label": "관리자", "deadlineMinutes": 30}, "quiet": []string{}, "newAppDefault": level}
				if code, out := f.do("PUT", "/api/v1/incidents/policy", put); code != 200 {
					t.Fatalf("policy: %d %v", code, out)
				}
			}
			f.srv.watchOnce(t.Context())
			code := 3
			ev := sfc.FixtureEvent{Scope: "app", Tenant: "shop", App: "php-shop", Node: "node-a", Target: "shop/php-shop/web/1", ExitCode: &code}
			for range 2 {
				clock.Add(1)
				x := ev
				x.Time, x.Kind, x.Code = clock.Load(), "task-exited", startRetryState
				fake.AddEvent(x)
			}
			f.srv.watchOnce(t.Context())
			if in := findIncident(t, f, "task-exited"); in != nil {
				t.Fatalf("the tries opened an incident: %v", in)
			}
			clock.Add(1)
			x := ev
			x.Time, x.Kind = clock.Load(), "task-start-gave-up"
			fake.AddEvent(x)
			f.srv.watchOnce(t.Context())
			if got := notes(t, f, "u-alice", NotifyOpsAlert); len(got) != 1 || got[0] != "컨테이너 시작 포기: php-shop web/1 (종료 코드 3)" {
				t.Fatalf("manager: %v", got)
			}
			if in := findIncident(t, f, "task-start-gave-up"); (in != nil) != (level != "off") {
				t.Fatalf("incident at %s: %v", level, in)
			}
			_, out := f.do("GET", "/api/v1/t/shop/apps/php-shop/alerts", nil)
			if items, _ := out["items"].([]any); len(items) != 1 {
				t.Fatalf("app page: %v", out)
			}
		})
	}
}

// A hand-over nobody read is taken from the apps' present state: after a
// start, and as an incident when incident response is switched on.
func TestStartGaveUpFromPresentState(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	fakeLogin(t, f, "admin")
	makeAutomation(t, f, "sfc-autofix", "a1b2c3d4-0000-4000-8000-0000000000d1", true, true)
	fake.SetStartTries("shop", "php-shop", []sfc.StartTry{{Tenant: "shop", App: "php-shop", Task: "1", Node: "node-a", Tries: 3, HandedOver: true}})
	fake.StopTask("shop", "php-shop", "web", "1")
	f.srv.watchOnce(t.Context())
	f.srv.watchOnce(t.Context())
	if got := notes(t, f, "u-alice", NotifyOpsAlert); len(got) != 1 {
		t.Fatalf("manager: %v", got)
	}
	if in := findIncident(t, f, "task-start-gave-up"); in != nil {
		t.Fatalf("incident while off: %v", in)
	}
	put := map[string]any{"revision": 0, "level": "suggest", "ratePerHour": 5, "approvers": map[string]any{"label": "관리자", "deadlineMinutes": 30}, "quiet": []string{}, "newAppDefault": "suggest"}
	if code, out := f.do("PUT", "/api/v1/incidents/policy", put); code != 200 {
		t.Fatalf("policy: %d %v", code, out)
	}
	// The read fails in the first round after switching on.
	for range 2 { // each tenant's apps
		fake.FailNext("apps", sfc.CodeUnavailable)
	}
	f.srv.watchOnce(t.Context())
	if in := findIncident(t, f, "task-start-gave-up"); in != nil {
		t.Fatalf("incident without the state read: %v", in)
	}
	clock.Add(60) // the parts that failed are read again after a minute
	f.srv.watchOnce(t.Context())
	_, out := f.do("GET", "/api/v1/incidents?limit=200", nil)
	n := 0
	items, _ := out["items"].([]any)
	for _, it := range items {
		if it.(map[string]any)["signal"] == "task-start-gave-up" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("incidents: %d %v", n, items)
	}
}
