// SPDX-License-Identifier: Apache-2.0

//go:build linux

package app

import (
	"os"
	"path/filepath"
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
