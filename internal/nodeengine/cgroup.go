// SPDX-License-Identifier: Apache-2.0

package nodeengine

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Root is where cgroup v2 is mounted.
const Root = "/sys/fs/cgroup"

// CgroupOf is the cgroup v2 directory of a process, from its /proc cgroup
// file ("0::/path"). "" when there is none.
func CgroupOf(root, procCgroup string) string {
	raw, err := os.ReadFile(procCgroup)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok && p != "/" {
			return filepath.Join(root, filepath.Clean("/"+p))
		}
	}
	return ""
}

// Counters fills c from the cgroup directory dir.
func Counters(dir string, c *Container) {
	c.CPU, c.Memory, c.IO = -1, -1, -1
	if dir == "" {
		return
	}
	for name, out := range map[string]*float64{"cpu.pressure": &c.CPU, "memory.pressure": &c.Memory, "io.pressure": &c.IO} {
		if v, ok := someAvg10(filepath.Join(dir, name)); ok {
			*out = v
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "memory.events"))
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if v, ok := strings.CutPrefix(line, "oom_kill "); ok {
			c.OOMKills, _ = strconv.ParseUint(v, 10, 64)
		}
	}
}

func someAvg10(path string) (float64, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "some ") {
			continue
		}
		for _, field := range strings.Fields(line) {
			if v, ok := strings.CutPrefix(field, "avg10="); ok {
				n, err := strconv.ParseFloat(v, 64)
				return n, err == nil
			}
		}
	}
	return 0, false
}
