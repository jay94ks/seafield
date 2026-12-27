// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// A wait for another service hands that service over after 10 minutes and
// tells about the waiting app after 30; both end with the wait.
func TestStartWaitHandOver(t *testing.T) {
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
			openWait := func(part string) bool {
				all, err := f.store.ListOpsAlerts()
				if err != nil {
					t.Fatal(err)
				}
				for _, a := range all {
					if a.Kind == alertStartWaiting && a.Open() && strings.Contains(a.Key, part) {
						return true
					}
				}
				return false
			}
			since := clock.Load()
			fake.SetStartTries("shop", "php-shop", []sfc.StartTry{{Tenant: "shop", App: "php-shop", Task: "1", Node: "node-a", WaitingSince: uint64(since), Waits: []string{"db/postgres"}}})
			round := func(after time.Duration) []string {
				clock.Store(since + int64(after/time.Second))
				f.srv.watchOnce(t.Context())
				return notes(t, f, "u-alice", NotifyOpsAlert)
			}
			if got := round(9 * time.Minute); len(got) != 0 {
				t.Fatalf("early: %v", got)
			}
			if got := round(11 * time.Minute); len(got) != 1 || got[0] != "다른 컨테이너가 db postgres의 정상을 기다림" {
				t.Fatalf("after 10 min: %v", got)
			}
			if in := findIncident(t, f, ruleStartWait); (in != nil) != (level != "off") {
				t.Fatalf("incident at %s: %v", level, in)
			}
			if got := round(13 * time.Minute); len(got) != 1 {
				t.Fatalf("told again: %v", got)
			}
			// An incident of the waited service keeps the open alert: the
			// container still waits.
			if err := f.store.PutIncident(&store.Incident{ID: "db-exit", Tenant: "shop", App: "db", Signal: "task-exited", State: incidentOpen}); err != nil {
				t.Fatal(err)
			}
			if got := round(15 * time.Minute); len(got) != 1 {
				t.Fatalf("with an incident of db: %v", got)
			}
			if !openWait("shop|db|") {
				t.Fatal("the hand-over alert was closed while the container still waits")
			}
			if got := round(31 * time.Minute); len(got) != 2 {
				t.Fatalf("after 30 min: %v", got)
			}
			fake.SetStartTries("shop", "php-shop", nil)
			round(33 * time.Minute)
			if openWait("") {
				t.Fatal("an alert stayed open after the wait")
			}
		})
	}
}

// A wait that was alerted while the response was off gets its incident as
// soon as the response is on, once, and people are not told again.
func TestStartWaitSwitchedOn(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	fakeLogin(t, f, "admin")
	makeAutomation(t, f, "sfc-autofix", "a1b2c3d4-0000-4000-8000-0000000000d1", true, true)
	since := clock.Load()
	fake.SetStartTries("shop", "php-shop", []sfc.StartTry{{Tenant: "shop", App: "php-shop", Task: "1", Node: "node-a", WaitingSince: uint64(since), Waits: []string{"db/postgres"}}})
	round := func(after time.Duration) int {
		clock.Store(since + int64(after/time.Second))
		f.srv.watchOnce(t.Context())
		return len(notes(t, f, "u-alice", NotifyOpsAlert))
	}
	incidents := func() (n int) {
		all, err := f.store.ListIncidents()
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range all {
			if in.Signal == ruleStartWait {
				n++
			}
		}
		return n
	}
	if told := round(11 * time.Minute); told != 1 || incidents() != 0 {
		t.Fatalf("off: told %d, incidents %d", told, incidents())
	}
	put := map[string]any{"revision": 0, "level": "suggest", "ratePerHour": 5, "approvers": map[string]any{"label": "관리자", "deadlineMinutes": 30}, "quiet": []string{}, "newAppDefault": "suggest"}
	if code, out := f.do("PUT", "/api/v1/incidents/policy", put); code != 200 {
		t.Fatalf("policy: %d %v", code, out)
	}
	// Within a minute of the last check.
	if told := round(11*time.Minute + 30*time.Second); told != 1 || incidents() != 1 {
		t.Fatalf("switched on: told %d, incidents %d", told, incidents())
	}
	signals := findIncident(t, f, ruleStartWait)
	round(15 * time.Minute)
	if again := findIncident(t, f, ruleStartWait); incidents() != 1 || fmt.Sprint(again["signals"]) != fmt.Sprint(signals["signals"]) {
		t.Fatalf("a later round added: %v", again)
	}
}

// A wait that ends while the response is off leaves nothing to raise when
// it is switched on.
func TestStartWaitEndedWhileOff(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	fakeLogin(t, f, "admin")
	makeAutomation(t, f, "sfc-autofix", "a1b2c3d4-0000-4000-8000-0000000000d1", true, true)
	since := clock.Load()
	fake.SetStartTries("shop", "php-shop", []sfc.StartTry{{Tenant: "shop", App: "php-shop", Task: "1", Node: "node-a", WaitingSince: uint64(since), Waits: []string{"db/postgres"}}})
	round := func(after time.Duration) {
		clock.Store(since + int64(after/time.Second))
		f.srv.watchOnce(t.Context())
	}
	round(11 * time.Minute)
	fake.SetStartTries("shop", "php-shop", nil)
	round(13 * time.Minute)
	if len(f.srv.startWaits) != 0 || len(f.srv.startWaitsOff) != 0 {
		t.Fatalf("kept: %v %v", f.srv.startWaits, f.srv.startWaitsOff)
	}
}
