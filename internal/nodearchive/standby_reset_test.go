// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func resetFixture(t *testing.T) (string, string, *fakeHost) {
	t.Helper()
	root := t.TempDir()
	standby := filepath.Join(root, "sfc-new")
	old := filepath.Join(root, "sfc")
	for _, d := range []string{standby, old} {
		if err := os.MkdirAll(filepath.Join(d, "raft"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "raft", "log"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(standby, CutoverMarker), []byte("open\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return standby, old, &fakeHost{active: map[string]bool{}}
}

// A standby's state directory is moved aside and replaced by an empty one with
// its mode; the old cluster's directory is not touched.
func TestResetStandbyMovesTheStandbyAsideAndLeavesTheOldClusterAlone(t *testing.T) {
	standby, old, host := resetFixture(t)
	at := time.Date(2026, 12, 25, 7, 0, 0, 0, time.UTC)
	aside, err := ResetStandby(ResetOptions{Host: host, StateDir: standby, Unit: "sfcd-new.service", Now: func() time.Time { return at }})
	if err != nil {
		t.Fatal(err)
	}
	if aside != standby+".reset-20261225T070000Z" {
		t.Fatalf("aside = %s", aside)
	}
	if left, _ := os.ReadDir(standby); len(left) != 0 {
		t.Fatalf("the standby directory is not empty: %v", left)
	}
	if info, _ := os.Stat(standby); info.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(aside, "raft", "log")); err != nil {
		t.Fatalf("the old standby state is gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(old, "raft", "log")); err != nil {
		t.Fatalf("the old cluster's directory was touched: %v", err)
	}
	// Once emptied there is no marker until the standby starts again: a second
	// reset is refused, which is what stops one on a directory that is not a
	// standby's.
	if _, err := ResetStandby(ResetOptions{Host: host, StateDir: standby, Unit: "sfcd-new.service"}); err == nil || !strings.Contains(err.Error(), "marker") {
		t.Fatalf("a second reset: %v", err)
	}
}

// It refuses, by name, anything that is not a standby waiting for its cutover.
func TestResetStandbyRefuses(t *testing.T) {
	cases := map[string]struct {
		prepare func(standby, old string, host *fakeHost) string
		want    string
	}{
		"the old cluster's directory has no marker": {func(_, old string, _ *fakeHost) string { return old }, "marker"},
		"the cutover is closed":                     {func(s, _ string, _ *fakeHost) string { os.Remove(filepath.Join(s, CutoverMarker)); return s }, "closed"},
		"the unit runs":                             {func(s, _ string, h *fakeHost) string { h.active["sfcd-new.service"] = true; return s }, "sfcd-new.service"},
		"a mount below":                             {func(s, _ string, h *fakeHost) string { h.mounts = []string{s + "/workload/inputs-memory"}; return s }, "mounted below"},
		"it was in service": {func(s, _ string, _ *fakeHost) string {
			os.WriteFile(filepath.Join(s, CutoverMarker), []byte(CutoverSwitched+"\n"), 0o600)
			return s
		}, "in service since the switch"},
		"an unknown marker": {func(s, _ string, _ *fakeHost) string {
			os.WriteFile(filepath.Join(s, CutoverMarker), []byte("?\n"), 0o600)
			return s
		}, "never emptied on a guess"},
		"an unreadable marker": {func(s, _ string, _ *fakeHost) string {
			p := filepath.Join(s, CutoverMarker)
			os.Remove(p)
			os.Mkdir(p, 0o700)
			return s
		}, "cannot be read"},
		"its own disk": {func(s, _ string, h *fakeHost) string { h.dataMount = true; return s }, "mount point"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			standby, old, host := resetFixture(t)
			dir := c.prepare(standby, old, host)
			if _, err := ResetStandby(ResetOptions{Host: host, StateDir: dir, Unit: "sfcd-new.service"}); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v (want %q)", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(dir, "raft", "log")); err != nil {
				t.Fatalf("a refused reset moved the directory: %v", err)
			}
		})
	}
}

// A standby start writes "open"; the first start without standby makes it
// "switched" (not when there is no marker); a standby start never takes it back.
func TestCutoverMarkerGoesOpenThenSwitchedAndStaysSwitched(t *testing.T) {
	dir := t.TempDir()
	if err := SwitchCutover(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCutover(dir); err == nil {
		t.Fatal("a start without standby made a marker where there was none")
	}
	for i, step := range []struct {
		do   func(string) error
		want string
	}{{WriteCutoverOpen, CutoverOpen}, {SwitchCutover, CutoverSwitched}, {WriteCutoverOpen, CutoverSwitched}, {SwitchCutover, CutoverSwitched}} {
		if err := step.do(dir); err != nil {
			t.Fatal(i, err)
		}
		if got, _ := ReadCutover(dir); got != step.want {
			t.Fatalf("step %d: the marker says %q, want %q", i, got, step.want)
		}
	}
}
