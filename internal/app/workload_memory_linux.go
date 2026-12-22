// SPDX-License-Identifier: Apache-2.0

//go:build linux

package app

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/membudget"
	"golang.org/x/sys/unix"
)

// hostMemory reads this machine's RAM and swap.
func hostMemory() (membudget.Host, bool) {
	var si unix.Sysinfo_t
	if unix.Sysinfo(&si) != nil || si.Totalram == 0 {
		return membudget.Host{}, false
	}
	unit := uint64(si.Unit)
	if unit == 0 {
		unit = 1
	}
	return membudget.Host{RAM: uint64(si.Totalram) * unit, Swap: uint64(si.Totalswap) * unit}, true
}

// slicePath is the workloads slice's cgroup v2 directory.
const slicePath = "/sys/fs/cgroup/" + workload.WorkloadsSlice

// writeSliceBudget sets memory.high and memory.swap.high of the workloads
// slice to the node's budget, and memory.low to the node's explicit
// reservations, never above the budget (workloads are never protected against
// sfcd and sfed's reserve). The slice exists once systemd has made it for the
// first container; until then there is nothing to set (false).
func writeSliceBudget(b membudget.Budget, protected uint64) (bool, error) {
	return writeBudgetTo(slicePath, b, protected)
}

// sliceLow is the slice's memory.low: the reservations, capped by the budget.
func sliceLow(b membudget.Budget, protected uint64) uint64 { return min(protected, b.RAM) }

func writeBudgetTo(dir string, b membudget.Budget, protected uint64) (bool, error) {
	if _, err := os.Stat(dir); err != nil {
		return false, nil
	}
	if err := writeIfChanged(filepath.Join(dir, "memory.high"), b.RAM); err != nil {
		return true, err
	}
	if err := writeIfChanged(filepath.Join(dir, "memory.low"), sliceLow(b, protected)); err != nil {
		return true, err
	}
	err := writeIfChanged(filepath.Join(dir, "memory.swap.high"), b.Swap)
	return true, err
}

func writeIfChanged(path string, v uint64) error {
	want := strconv.FormatUint(v, 10)
	if cur, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(cur)) == want {
		return nil
	}
	return os.WriteFile(path, []byte(want), 0)
}
