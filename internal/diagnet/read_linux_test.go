// SPDX-License-Identifier: Apache-2.0

package diagnet

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Host reads this test's own namespace: it has at least loopback with its
// address and a local route, and ip_forward is one of the sysctls.
func TestHostReadsLoopback(t *testing.T) {
	ns := Host()
	var lo *Link
	for i := range ns.Links {
		if ns.Links[i].Name == "lo" {
			lo = &ns.Links[i]
		}
	}
	if lo == nil || lo.Type != "device" || len(lo.Addrs) == 0 {
		t.Fatalf("lo = %+v, errors %v", lo, ns.Errors)
	}
	local := false
	for _, r := range ns.Routes {
		local = local || r.Dev == "lo" && r.Type == "local"
	}
	if !local || ns.Sysctls["net/ipv4/ip_forward"] == "" || len(ns.Rules) == 0 {
		t.Fatalf("routes %d (local %v), rules %d, sysctls %v, errors %v", len(ns.Routes), local, len(ns.Rules), ns.Sysctls, ns.Errors)
	}
}

// Container reads another namespace: a child in its own network namespace
// (unshare -n) has only loopback, down, and its own sysctls. The host is
// refused as a container.
func TestContainerReadsItsOwnNamespace(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root for unshare -n")
	}
	cmd := exec.Command("unshare", "-n", "sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip("unshare:", err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	path := fmt.Sprintf("/proc/%d/ns/net", pid)
	self, _ := os.Stat("/proc/self/ns/net")
	for i := 0; ; i++ { // unshare runs before sleep: wait for the new namespace
		if st, err := os.Stat(path); err == nil && !os.SameFile(st, self) {
			break
		}
		if i > 100 {
			t.Fatal("child never left the host namespace")
		}
		time.Sleep(20 * time.Millisecond)
	}
	ns, err := Container("c1", path, pid)
	if err != nil {
		t.Fatal(err)
	}
	if ns.Name != "c1" || len(ns.Links) != 1 || ns.Links[0].Name != "lo" || ns.Links[0].Up || ns.Sysctls["net/ipv4/ip_forward"] == "" {
		t.Fatalf("namespace = %+v", ns)
	}
	if _, err := Container("host", "/proc/self/ns/net", os.Getpid()); err != ErrNamespace {
		t.Fatalf("host as a container: %v", err)
	}
	if _, err := Container("c1", path, os.Getpid()); err != ErrNamespace {
		t.Fatalf("sandbox and pid differ: %v", err)
	}
}
