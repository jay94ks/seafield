// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/workload"
)

// daemonSlicePath is the cgroup v2 directory of sfc-daemons.slice, which
// holds sfcd.service and sfed.service (packaging/systemd).
var daemonSlicePath = workload.SliceDir(workload.DaemonsSlice)

func applyDaemonSlice(high uint64) (applied bool, current, anon, file uint64) {
	return applyDaemonSliceAt(daemonSlicePath, high)
}

func applyDaemonSliceAt(dir string, high uint64) (applied bool, current, anon, file uint64) {
	if _, err := os.Stat(dir); err != nil {
		return false, 0, 0, 0
	}
	applied = writeIfChanged(filepath.Join(dir, "memory.high"), high) == nil
	current = readCgroupNumber(filepath.Join(dir, "memory.current"))
	if raw, err := os.ReadFile(filepath.Join(dir, "memory.stat")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			f := strings.Fields(line)
			if len(f) != 2 {
				continue
			}
			n, _ := strconv.ParseUint(f[1], 10, 64)
			switch f[0] {
			case "anon":
				anon = n
			case "file":
				file = n
			}
		}
	}
	return applied, current, anon, file
}

func readCgroupNumber(path string) uint64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	return n
}

// daemonLow is the memory the daemons' slice is protected for: three quarters
// of its memory.high, so a leak is held by the bound and not by the others.
func daemonLow(high uint64) uint64 { return high - high/4 }

// cgroup2RecursiveProt reports whether the /proc/mounts text mounts cgroup2
// with memory_recursiveprot. Without it a memory.low on a slice protects the
// slice's own pages but not those of the services inside it.
func cgroup2RecursiveProt(mounts string) bool {
	for _, line := range strings.Split(mounts, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[2] == "cgroup2" {
			for _, o := range strings.Split(f[3], ",") {
				if o == "memory_recursiveprot" {
					return true
				}
			}
		}
	}
	return false
}

// applyDaemonLow writes memory.low of the daemons' slice and returns the
// value, or 0 and the reason it was not applied. Nothing is written without
// memory_recursiveprot: the protection would not reach sfcd and sfed.
func applyDaemonLow(high uint64) (low uint64, reason string) {
	raw, _ := os.ReadFile("/proc/mounts")
	return applyDaemonLowAt(daemonSlicePath, string(raw), high)
}

func applyDaemonLowAt(dir, mounts string, high uint64) (uint64, string) {
	if !cgroup2RecursiveProt(mounts) {
		return 0, "cgroup2 is not mounted with memory_recursiveprot"
	}
	low := daemonLow(high)
	if err := writeIfChanged(filepath.Join(dir, "memory.low"), low); err != nil {
		return 0, "memory.low of " + dir + " cannot be written"
	}
	return low, ""
}

// parentSlicePath is sfc.slice, the parent of the daemons' and the workloads'
// slice. A child is protected only as far as its parent is.
var parentSlicePath = filepath.Dir(daemonSlicePath)

// syncParentLow writes sfc.slice's memory.low as the sum of its children's,
// which are written by syncDaemonMemory and nodeMemoryLoop. The parent's own
// value caps the protection of both; left at 0 it protects neither. It returns
// the value and an error text, empty when the write held or the slice is
// missing.
func syncParentLow() (uint64, string) {
	return syncParentLowAt(parentSlicePath, daemonSlicePath, slicePath)
}

func syncParentLowAt(parent string, children ...string) (uint64, string) {
	if _, err := os.Stat(parent); err != nil {
		return 0, ""
	}
	var sum uint64
	for _, c := range children {
		sum += readCgroupNumber(filepath.Join(c, "memory.low"))
	}
	if err := writeIfChanged(filepath.Join(parent, "memory.low"), sum); err != nil {
		return sum, "memory.low of " + parent + " cannot be written"
	}
	return sum, ""
}
