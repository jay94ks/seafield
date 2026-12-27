// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// What is wrong when the watcher starts to read is raised once, with no
// event; a restart of the web, or a person closing it, raises nothing again.
func TestPresentStateLook(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	fake.SetNodeStatus("node-c", "unreachable")
	fakeLogin(t, f, "admin")
	makeAutomation(t, f, "sfc-autofix", "a1b2c3d4-0000-4000-8000-0000000000d1", true, true)
	put := map[string]any{"revision": 0, "level": "suggest", "ratePerHour": 5, "approvers": map[string]any{"label": "관리자", "deadlineMinutes": 30}, "quiet": []string{}, "newAppDefault": "suggest"}
	if code, out := f.do("PUT", "/api/v1/incidents/policy", put); code != 200 {
		t.Fatalf("policy: %d %v", code, out)
	}
	count := func() int {
		all, err := f.store.ListIncidents()
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	f.srv.watchOnce(t.Context())
	first := count()
	if findIncident(t, f, "node-unreachable") == nil {
		t.Fatalf("not found by looking: %d", first)
	}
	// A person closes all of them; the web starts again an hour later.
	all, err := f.store.ListIncidents()
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range all {
		if _, err := f.store.UpdateIncident(in.ID, func(x *store.Incident) error { x.State = incidentClosed; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	clock.Store(clock.Load() + int64(time.Hour/time.Second))
	f.srv.startTriesRead = false
	f.srv.watchOnce(t.Context())
	if got := count(); got != first {
		t.Fatalf("raised again: %d then %d", first, got)
	}
}

// Only a container that should run and has ended badly, or fails its check,
// is something to raise from one look.
func TestFailingTask(t *testing.T) {
	for _, c := range []struct {
		task sfc.Task
		want string
	}{
		{sfc.Task{Desired: "running", Observed: "exited", ExitCode: 1}, "task-exited"},
		{sfc.Task{Desired: "running", Observed: "running", LastCheck: "http fail"}, "probe-failed"},
		{sfc.Task{Desired: "running", Observed: "exited"}, ""},
		{sfc.Task{Desired: "stopped", Observed: "exited", ExitCode: 1}, ""},
		{sfc.Task{Desired: "running", Observed: "restarting", ExitCode: 1}, ""},
		{sfc.Task{Desired: "running", Observed: "running", LastCheck: "http unknown"}, ""},
	} {
		if got := failingTask(c.task); got != c.want {
			t.Errorf("%+v: %q, want %q", c.task, got, c.want)
		}
	}
}

// A stopped container found by looking: raised once and only suggested even
// under automatic handling; closed by a person it stays closed; a new run
// that ends badly again is raised again. A server whose disks cannot be
// read does not hide the rest, and only it is read again.
func TestPresentStateContainer(t *testing.T) {
	f, fake, clock := incidentFixture(t)
	fakeLogin(t, f, "admin")
	makeAutomation(t, f, "sfc-autofix", "a1b2c3d4-0000-4000-8000-0000000000d1", true, true)
	put := map[string]any{"revision": 0, "level": "auto-low", "ratePerHour": 5, "approvers": map[string]any{"label": "관리자", "deadlineMinutes": 30}, "quiet": []string{}, "newAppDefault": "auto-low"}
	if code, out := f.do("PUT", "/api/v1/incidents/policy", put); code != 200 {
		t.Fatalf("policy: %d %v", code, out)
	}
	// the fixture's server observations are of its own time
	fake.SetClock(func() time.Time { return time.Unix(1795251600, 0) })
	fake.SetNodeStatus("node-c", "unreachable")
	fake.CrashTask("shop", "php-shop", "web", "1", 1, clock.Load()-3600)
	exited := func() (out []*store.Incident) {
		all, err := f.store.ListIncidents()
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range all {
			if in.Signal == "task-exited" && in.App == "php-shop" {
				out = append(out, in)
			}
		}
		return out
	}
	restart := func(after time.Duration) {
		clock.Add(int64(after / time.Second))
		f.srv.startTriesRead = false
		f.srv.watchOnce(t.Context())
	}
	fake.FailNext("node-disks", sfc.CodeUnavailable)
	f.srv.watchOnce(t.Context())
	got := exited()
	if len(got) != 1 || got[0].Decision.Kind != decisionPending {
		t.Fatalf("first look: %d %+v", len(got), got)
	}
	if findIncident(t, f, "node-unreachable") == nil {
		t.Fatal("a failed disk list hid the servers")
	}
	if len(f.srv.look.missing) != 1 || f.srv.look.missing[0].kind != partDisks {
		t.Fatalf("missing: %+v", f.srv.look.missing)
	}
	clock.Add(30)
	f.srv.watchOnce(t.Context())
	if len(f.srv.look.missing) != 1 {
		t.Fatalf("read again too soon: %+v", f.srv.look.missing)
	}
	clock.Add(40)
	f.srv.watchOnce(t.Context())
	if len(f.srv.look.missing) != 0 {
		t.Fatalf("still missing: %+v", f.srv.look.missing)
	}
	if _, err := f.store.UpdateIncident(got[0].ID, func(x *store.Incident) error { x.State = incidentClosed; return nil }); err != nil {
		t.Fatal(err)
	}
	restart(time.Minute)
	if n := len(exited()); n != 1 {
		t.Fatalf("closed, unchanged, raised again: %d", n)
	}
	fake.CrashTask("shop", "php-shop", "web", "1", 1, clock.Load()+1)
	restart(time.Minute)
	if n := len(exited()); n != 2 {
		t.Fatalf("a new run that ended badly: %d", n)
	}
}
