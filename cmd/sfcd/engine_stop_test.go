// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUnmountUnder(t *testing.T) {
	info := filepath.Join(t.TempDir(), "mountinfo")
	lines := "" +
		"22 1 8:1 / / rw - ext4 /dev/sda1 rw\n" +
		"30 22 8:2 / /var/lib/sfe rw - ext4 /dev/sdb1 rw\n" +
		"31 30 0:40 / /var/lib/sfe/rootfs/overlayfs/abc rw - overlay overlay rw\n" +
		"32 22 0:41 / /run/sfe/volumes/v1 rw - ext4 /dev/sdc1 rw\n" +
		"33 32 0:42 / /run/sfe/volumes/v1/sub rw - tmpfs tmpfs rw\n" +
		"34 22 0:43 / /var/lib/sfc/workload/fixed/mounts/a\\040b/data rw - ext4 /dev/sdd1 rw\n" +
		"35 22 0:44 / /var/lib/sfc/identity rw - tmpfs tmpfs rw\n" +
		"36 22 0:45 / /run/sfed-other rw - tmpfs tmpfs rw\n" +
		"37 22 0:46 / /run/sfe/busy rw - tmpfs tmpfs rw\n" +
		"38 32 0:47 / /run/sfe/volumes/v1/sub rw - tmpfs tmpfs rw\n"
	if err := os.WriteFile(info, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls []string
	n, left := unmountUnder(info, []string{"/run/sfe", "/var/lib/sfe", "/var/lib/sfc/workload"}, func(p string, flags int) error {
		if p == "/run/sfe/busy" {
			return errors.New("busy")
		}
		if p == "/run/sfe/volumes/v1" && flags != unix.MNT_DETACH {
			return errors.New("busy")
		}
		calls = append(calls, p)
		b, _ := os.ReadFile(info)
		var keep []string
		gone := false
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if !gone && strings.Contains(l, " "+strings.ReplaceAll(p, " ", `\040`)+" ") {
				gone = true
				continue
			}
			keep = append(keep, l)
		}
		return os.WriteFile(info, []byte(strings.Join(keep, "\n")+"\n"), 0o600)
	})
	if n != 5 || !reflect.DeepEqual(left, []string{"/run/sfe/busy"}) {
		t.Fatalf("n=%d left=%v calls=%v", n, left, calls)
	}
	if calls[0] != "/var/lib/sfc/workload/fixed/mounts/a b/data" && calls[0] != "/var/lib/sfe/rootfs/overlayfs/abc" {
		t.Fatalf("deepest first: %v", calls)
	}
	for _, c := range calls {
		if c == "/var/lib/sfe" || c == "/var/lib/sfc/identity" || c == "/run/sfed-other" {
			t.Fatalf("unmounted %s", c)
		}
	}
	sub, v1 := -1, -1
	for i, c := range calls {
		switch c {
		case "/run/sfe/volumes/v1/sub":
			if sub < 0 {
				sub = i
			}
		case "/run/sfe/volumes/v1":
			v1 = i
		}
	}
	if sub < 0 || v1 < 0 || sub > v1 {
		t.Fatalf("child before parent: %v", calls)
	}
}

func TestKillEngineCgroups(t *testing.T) {
	root := t.TempDir()
	mk := func(p, events string) string {
		d := filepath.Join(root, p)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "cgroup.events"), []byte(events), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	a, b, docker := id64("a"), id64("b"), id64("d")
	ids := map[string]bool{a: true, b: true}
	sfed := mk("system.slice/sfed.service", "populated 1\nfrozen 0\n")
	scope := mk("system.slice/docker-"+a+".scope", "populated 1\n")
	fs := mk("docker/"+b, "populated 1\n")
	empty := mk("system.slice/docker-"+b+".scope", "populated 0\n")
	other := mk("system.slice/sfcd.service", "populated 1\n")
	dockers := mk("system.slice/docker-"+docker+".scope", "populated 1\n")
	if n := killEngineCgroups(root, ids, 0, io.Discard); n != 3 {
		t.Fatalf("killed %d", n)
	}
	for _, d := range []string{sfed, scope, fs} {
		if b, _ := os.ReadFile(filepath.Join(d, "cgroup.kill")); string(b) != "1" {
			t.Errorf("%s not killed", d)
		}
	}
	for _, d := range []string{empty, other, dockers} {
		if _, err := os.Stat(filepath.Join(d, "cgroup.kill")); err == nil {
			t.Errorf("%s killed", d)
		}
	}
}

func id64(c string) string { return strings.Repeat(c, 64) }

func TestEngineCgroup(t *testing.T) {
	ids := map[string]bool{id64("a"): true}
	for _, c := range []struct {
		parent, name string
		want         bool
	}{
		{"system.slice", "sfed.service", true},
		{"system.slice", "docker-" + id64("a") + ".scope", true},
		{"docker", id64("a"), true},
		{"system.slice", "docker-" + id64("b") + ".scope", false},
		{"docker", id64("b"), false},
		{"system.slice", id64("a"), false},
		{"system.slice", "sfcd.service", false},
	} {
		if engineCgroup(c.parent, c.name, ids) != c.want {
			t.Errorf("%s/%s", c.parent, c.name)
		}
	}
}

func TestEngineShim(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want bool
	}{
		{[]string{"/usr/lib/sfc/bin/containerd-shim-runc-v2", "-namespace", "moby", "-id", "x", "-address", "/run/sfe/containerd/containerd.sock"}, true},
		{[]string{"containerd-shim-runc-v2", "-address=/run/sfe/containerd/containerd.sock"}, true},
		{[]string{"/usr/bin/containerd-shim-runc-v2", "-namespace", "moby", "-address", "/run/containerd/containerd.sock"}, false},
		{[]string{"/usr/bin/sleep", "-address", "/run/sfe/x"}, false},
		{[]string{"containerd-shim-runc-v2"}, false},
	} {
		if engineShim(c.argv, "/run/sfe/") != c.want {
			t.Errorf("%v", c.argv)
		}
	}
}

func TestClearRuncStates(t *testing.T) {
	root := t.TempDir()
	id := func(c string) string { return strings.Repeat(c, 64) }
	state := func(rt, ns, name, body string) string {
		dir := filepath.Join(root, rt, ns, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	gone := state("runtime-runc", "moby", id("a"), `{"init_process_pid":4242,"init_process_start":7}`)
	running := state("runtime-runc", "moby", id("b"), `{"init_process_pid":99,"init_process_start":8}`)
	unreadable := state("runtime-runc", "moby", id("c"), "")
	other := state("runtime-runc", "moby", "not-a-container", `{"init_process_pid":4242}`)
	outside := state("containerd", "daemon", id("d"), `{"init_process_pid":4242}`)
	if got := runcStates(root); len(got) != 3 || got[id("a")][0] != gone || got[id("b")][0] != running {
		t.Fatalf("runc states: %v", got)
	}
	alive := func(pid int, start uint64) bool { return pid == 99 && start == 8 }
	n, kept := clearRuncStates(root, alive)
	if n != 2 || !reflect.DeepEqual(kept, []string{running}) {
		t.Fatalf("cleared %d kept %v", n, kept)
	}
	for _, dir := range []string{gone, unreadable} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left: %v", dir, err)
		}
	}
	for _, dir := range []string{running, other, outside} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("%s removed: %v", dir, err)
		}
	}
}

func TestProcAlive(t *testing.T) {
	proc := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proc, "7"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Field 22 (starttime) is 12345; the name holds a space and a paren.
	stat := "7 (runc init) x) S 1 7 7 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 12345 1000 10\n"
	if err := os.WriteFile(filepath.Join(proc, "7", "stat"), []byte(stat), 0o600); err != nil {
		t.Fatal(err)
	}
	if !procAlive(proc, 7, 12345) || !procAlive(proc, 7, 0) || procAlive(proc, 7, 54321) || procAlive(proc, 8, 12345) {
		t.Fatal("procAlive")
	}
}
