// SPDX-License-Identifier: Apache-2.0

//go:build linux

package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/workload/membudget"
)

func TestSliceBudgetWritten(t *testing.T) {
	b := membudget.Budget{RAM: 6 << 30, Swap: 2 << 30}
	if ok, err := writeBudgetTo(filepath.Join(t.TempDir(), "absent"), b, 0); ok || err != nil {
		t.Fatal("a slice that does not exist yet is not an error", ok, err)
	}
	dir := t.TempDir()
	for i := 0; i < 2; i++ { // the second write finds the values already there
		if ok, err := writeBudgetTo(dir, b, 1<<30); !ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	for f, want := range map[string]string{"memory.high": "6442450944", "memory.swap.high": "2147483648", "memory.low": "1073741824"} {
		if got, _ := os.ReadFile(filepath.Join(dir, f)); string(got) != want {
			t.Fatal(f, string(got))
		}
	}
}

// memory.low is the node's explicit reservations, never above the budget.
func TestSliceLowNeverExceedsTheBudget(t *testing.T) {
	b := membudget.Budget{RAM: 6 << 30}
	if got := sliceLow(b, 2<<30); got != 2<<30 {
		t.Fatal("reservations under the budget", got)
	}
	if got := sliceLow(b, 9<<30); got != 6<<30 {
		t.Fatal("reservations over the budget protect more than the budget", got)
	}
	if got := sliceLow(b, 0); got != 0 {
		t.Fatal("no reservations, no protection", got)
	}
}

// systemd keeps sfc-workloads.slice inside sfc.slice; the budget is written
// there and logged when it changes.
func TestSliceBudgetGoesToTheNestedSlice(t *testing.T) {
	if slicePath != "/sys/fs/cgroup/sfc.slice/sfc-workloads.slice" {
		t.Fatal(slicePath)
	}
	b := membudget.Budget{RAM: 100, Swap: 50}
	if line := sliceBudgetNote(false, nil, b); line != "" {
		t.Fatal("a node without containers logs", line)
	}
	if line := sliceBudgetNote(true, nil, b); !strings.Contains(line, "memory.high 100") || !strings.Contains(line, "memory.swap.high 50") {
		t.Fatal(line)
	}
	if line := sliceBudgetNote(true, errors.New("denied"), b); !strings.Contains(line, "not applied") || !strings.Contains(line, "denied") {
		t.Fatal(line)
	}
}
