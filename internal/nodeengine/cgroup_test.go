// SPDX-License-Identifier: Apache-2.0

package nodeengine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCountersReadTheContainerCgroup(t *testing.T) {
	root := t.TempDir()
	proc := filepath.Join(root, "proc-cgroup")
	dir := filepath.Join(root, "sfc.slice", "c.scope")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		proc:                                  "0::/sfc.slice/c.scope\n",
		filepath.Join(dir, "cpu.pressure"):    "some avg10=1.50 avg60=0.00 avg300=0.00 total=1\nfull avg10=9.00 total=1\n",
		filepath.Join(dir, "memory.pressure"): "some avg10=0.00 total=0\n",
		filepath.Join(dir, "memory.events"):   "low 0\noom 3\noom_kill 2\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var c Container
	Counters(CgroupOf(root, proc), &c)
	if c.CPU != 1.5 || c.Memory != 0 || c.IO != -1 || c.OOMKills != 2 {
		t.Fatalf("%+v", c)
	}
	Counters(CgroupOf(root, filepath.Join(root, "gone")), &c)
	if c.CPU != -1 || c.Memory != -1 {
		t.Fatalf("no cgroup: %+v", c)
	}
}
