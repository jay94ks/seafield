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
const daemonSlicePath = "/sys/fs/cgroup/" + workload.DaemonsSlice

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
