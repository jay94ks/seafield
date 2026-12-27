// SPDX-License-Identifier: Apache-2.0

//go:build linux

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonSliceGetsItsHighAndReportsAnonAndFile(t *testing.T) {
	if applied, _, _, _ := applyDaemonSliceAt(filepath.Join(t.TempDir(), "none"), 1<<30); applied {
		t.Fatal("a missing slice reported as applied")
	}
	dir := t.TempDir()
	must := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must("memory.current", "7340032\n")
	must("memory.stat", "anon 2097152\nfile 4194304\nkernel 1048576\n")
	applied, current, anon, file := applyDaemonSliceAt(dir, 214748364)
	if !applied || current != 7340032 || anon != 2097152 || file != 4194304 {
		t.Fatal(applied, current, anon, file)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "memory.high"))
	if string(got) != "214748364" {
		t.Fatalf("memory.high = %q", got)
	}
}

func TestDaemonBoundIsLoggedOnlyWhenItChanges(t *testing.T) {
	missing := DaemonMemory{High: 1 << 29, Source: "node.yaml memory.daemons"}
	applied := missing
	applied.Applied = true
	raised := applied
	raised.High = 1 << 30
	for _, c := range []struct {
		previous *DaemonMemory
		now      DaemonMemory
		want     string
	}{
		{nil, missing, "not applied"},
		{&missing, missing, ""},
		{&missing, applied, "536870912 bytes (node.yaml memory.daemons)"},
		{&applied, applied, ""},
		{&applied, raised, "1073741824 bytes"},
		{&applied, missing, "not applied"},
	} {
		got := daemonMemoryNote(c.previous, c.now)
		if (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.now, got, c.want)
		}
	}
}

const recursiveMounts = "cgroup2 /sys/fs/cgroup cgroup2 rw,nosuid,nodev,noexec,relatime,nsdelegate,memory_recursiveprot 0 0\n"

func TestRecursiveProtIsReadFromTheMountOptions(t *testing.T) {
	for name, c := range map[string]struct {
		mounts string
		want   bool
	}{
		"mounted with it": {recursiveMounts, true},
		"without":         {"cgroup2 /sys/fs/cgroup cgroup2 rw,nosuid,nodev,noexec,relatime 0 0\n", false},
		"v1 only":         {"cgroup /sys/fs/cgroup/memory cgroup rw,memory 0 0\n", false},
		"a similar word":  {"cgroup2 /x cgroup2 rw,memory_recursiveprot2 0 0\n", false},
		"empty":           {"", false},
	} {
		if got := cgroup2RecursiveProt(c.mounts); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestDaemonLowIsThreeQuartersOfHighAndFollowsIt(t *testing.T) {
	dir := t.TempDir()
	low, reason := applyDaemonLowAt(dir, recursiveMounts, 512<<20)
	if reason != "" || low != 384<<20 {
		t.Fatal(low, reason)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "memory.low"))
	if string(got) != "402653184" {
		t.Fatalf("memory.low = %q", got)
	}
	// node.yaml memory.daemons changed: the protection follows.
	low, reason = applyDaemonLowAt(dir, recursiveMounts, 1<<30)
	got, _ = os.ReadFile(filepath.Join(dir, "memory.low"))
	if reason != "" || low != 768<<20 || string(got) != "805306368" {
		t.Fatal(low, reason, string(got))
	}
	if daemonLow(1<<30) >= 1<<30 {
		t.Fatal("the protection reaches the bound")
	}
}

func TestDaemonLowIsNotClaimedWithoutRecursiveProt(t *testing.T) {
	dir := t.TempDir()
	low, reason := applyDaemonLowAt(dir, "cgroup2 /sys/fs/cgroup cgroup2 rw,relatime 0 0\n", 1<<30)
	if low != 0 || !strings.Contains(reason, "memory_recursiveprot") {
		t.Fatal(low, reason)
	}
	if _, err := os.Stat(filepath.Join(dir, "memory.low")); err == nil {
		t.Fatal("memory.low was written without recursive protection")
	}
	if low, reason = applyDaemonLowAt(filepath.Join(dir, "missing"), recursiveMounts, 1<<30); low != 0 || reason == "" {
		t.Fatal("a slice that cannot be written reported as protected", low, reason)
	}
}

func TestParentLowIsTheSumOfItsChildren(t *testing.T) {
	parent, daemons, workloads := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(dir, v string) {
		if err := os.WriteFile(filepath.Join(dir, "memory.low"), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(daemons, "402653184\n")
	write(workloads, "1073741824\n")
	sum, reason := syncParentLowAt(parent, daemons, workloads)
	got, _ := os.ReadFile(filepath.Join(parent, "memory.low"))
	if reason != "" || sum != 402653184+1073741824 || string(got) != "1476395008" {
		t.Fatal(sum, reason, string(got))
	}
	// A child unprotected: the parent holds the other's only.
	write(workloads, "0\n")
	if sum, _ = syncParentLowAt(parent, daemons, workloads); sum != 402653184 {
		t.Fatal(sum)
	}
	// No slice, nothing to write and nothing to report.
	if sum, reason = syncParentLowAt(filepath.Join(parent, "none"), daemons); sum != 0 || reason != "" {
		t.Fatal(sum, reason)
	}
}

func TestDaemonLowIsLoggedWhenItChanges(t *testing.T) {
	base := DaemonMemory{High: 1 << 30, Source: "default 10% of RAM", Applied: true}
	without := base
	without.LowReason = "cgroup2 is not mounted with memory_recursiveprot"
	with := base
	with.Low = 768 << 20
	for _, c := range []struct {
		previous *DaemonMemory
		now      DaemonMemory
		want     string
	}{
		{nil, without, "protected memory not applied: cgroup2 is not mounted with memory_recursiveprot"},
		{&without, without, ""},
		{&without, with, "protected below 805306368"},
		{&with, with, ""},
	} {
		got := daemonMemoryNote(c.previous, c.now)
		if (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.now, got, c.want)
		}
	}
}
