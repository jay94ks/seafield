// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMemoryProfileGate(t *testing.T) {
	var g memoryProfileGate
	t0 := time.Unix(1000, 0)
	if g.due(900<<20, t0) {
		t.Fatal("under the first step")
	}
	if !g.due(1<<30, t0) {
		t.Fatal("first step at 1 GiB")
	}
	if g.due(1<<30+100<<20, t0.Add(time.Hour)) {
		t.Fatal("same step twice")
	}
	if g.due(1536<<20, t0.Add(time.Minute)) {
		t.Fatal("the next step inside 5 minutes")
	}
	if !g.due(1536<<20, t0.Add(6*time.Minute)) {
		t.Fatal("a step that waited is still due later")
	}
	if !g.due(3<<30, t0.Add(20*time.Minute)) {
		t.Fatal("a jump over several steps writes once")
	}
	if g.due(3<<30+100<<20, t0.Add(40*time.Minute)) {
		t.Fatal("the step after a jump is the next multiple")
	}
	if !g.due(3584<<20, t0.Add(40*time.Minute)) {
		t.Fatal("3.5 GiB is the next step")
	}
	g.due(500<<20, t0.Add(2*time.Hour))
	if !g.due(1<<30, t0.Add(3*time.Hour)) {
		t.Fatal("a heap that fell back starts over")
	}
}

func TestMemoryProfilesKeepNewestSix(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profiles")
	for i := 0; i < 5; i++ {
		paths, err := writeMemoryProfiles(dir, time.Unix(int64(1000+i*400), 0))
		if err != nil || len(paths) != 2 {
			t.Fatal(paths, err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != memoryProfileKeep {
		t.Fatal(len(entries), err)
	}
	oldest := time.Unix(1000+2*400, 0).UTC().Format("20060102T150405Z")
	if _, err := os.Stat(filepath.Join(dir, "heap-"+oldest+".pb.gz")); err != nil {
		t.Fatal("the newest three pairs are kept", err)
	}
	gone := time.Unix(1000+400, 0).UTC().Format("20060102T150405Z")
	if _, err := os.Stat(filepath.Join(dir, "heap-"+gone+".pb.gz")); err == nil {
		t.Fatal("an older profile was kept")
	}
}

func TestDiagnosticHeapProfileSharesTheDirectoryAndKeepCount(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profiles")
	base := time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		if _, err := writeMemoryProfiles(dir, base.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	path, err := writeDiagnosticHeap(dir, base.Add(10*time.Minute), []byte{0x1f, 0x8b, 1})
	if err != nil || filepath.Base(path) != "heap-20261213T061000Z-diag.pb.gz" {
		t.Fatal(path, err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("diag profile mode", st, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != memoryProfileKeep {
		t.Fatalf("%d files kept, want %d", len(entries), memoryProfileKeep)
	}
	// The newest file survives the prune, the oldest automatic ones go.
	if _, err := os.Stat(path); err != nil {
		t.Fatal("the diagnostics profile was pruned at once")
	}
	if _, err := os.Stat(filepath.Join(dir, "heap-20261213T060000Z.pb.gz")); err == nil {
		t.Fatal("the oldest profile was kept")
	}
}

func TestGoroutineTopSummarizesTheLargestStacks(t *testing.T) {
	text := "goroutine profile: total 7\n5 @ 0x1 0x2\n#\t0x1\tpkg.worker+0x20\t/a/b.go:10\n#\t0x2\tpkg.main+0x5\t/a/c.go:3\n\n1 @ 0x3\n#\t0x3\tpkg.other+0x9\t/a/d.go:4\n\n1 @ 0x4\n#\t0x4\tpkg.third+0x1\t/a/e.go:5\n"
	got := parseGoroutineTop(text, 2)
	if len(got) != 2 || got[0] != (GoroutineGroup{5, "pkg.worker"}) || got[1].Count != 1 {
		t.Fatalf("%v", got)
	}
	if live := goroutineTop(3); len(live) == 0 || live[0].Count < 1 || live[0].Frame == "" {
		t.Fatalf("live: %v", live)
	}
}

func TestDiagnosticCPUProfileIsKeptApartFromMemoryProfiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := writeMemoryProfiles(dir, time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	var last string
	for i := 0; i < 5; i++ {
		var err error
		last, err = writeDiagnosticCPU(dir, time.Date(2026, 12, 14, 2, i, 0, 0, time.UTC), []byte("cpu"))
		if err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	cpu, other := 0, 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "cpu-") {
			cpu++
		} else {
			other++
		}
	}
	if cpu != cpuProfileKeep || other != 2 {
		t.Fatalf("cpu files %d (keep %d), memory profiles %d (want 2)", cpu, cpuProfileKeep, other)
	}
	if _, err := os.Stat(last); err != nil || !strings.HasSuffix(last, "cpu-20261214T020400Z-diag.pb.gz") {
		t.Fatalf("newest cpu profile missing: %s %v", last, err)
	}
}
