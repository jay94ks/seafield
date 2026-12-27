// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// What a build's lists do not allow is kept, once each; what they allow and
// what other sources send is not.
func TestRealBuildBlockedDestinationsAreKept(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("owned isolated network namespace required")
	}
	if current, err := os.Readlink("/proc/self/ns/net"); err != nil || current == host || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host mutation", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	run := func(args ...string) {
		t.Helper()
		if raw, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatal(strings.Join(args, " "), err, string(raw))
		}
	}
	run("ip", "link", "set", "lo", "up")
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := func(ns, device, gateway, address string) {
		run("ip", "netns", "add", ns)
		t.Cleanup(func() { _ = exec.Command("ip", "netns", "del", ns).Run() })
		run("ip", "link", "add", device, "type", "veth", "peer", "name", "eth0", "netns", ns)
		run("ip", "addr", "add", gateway+"/24", "dev", device)
		run("ip", "link", "set", device, "up")
		run("ip", "-n", ns, "addr", "add", address+"/24", "dev", "eth0")
		run("ip", "-n", ns, "link", "set", "eth0", "up")
		run("ip", "-n", ns, "route", "add", "default", "via", gateway)
	}
	link("blocked-build", "vbuild", "198.18.0.1", "198.18.0.2")
	link("blocked-out", "vout", "192.0.2.1", "192.0.2.10")
	// Refused destinations have to be routable to reach the forward hook.
	run("ip", "route", "add", "default", "via", "192.0.2.10", "dev", "vout")
	build := netip.MustParseAddr("198.18.0.2")
	job := [32]byte{7}
	if err := SetEgress([]EgressSource{{Source: build, Allow: []netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")}}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = SetEgress(nil) })
	if err := WatchBlocked(job, build); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = UnwatchBlocked(job) })
	connect := func(address, port string) {
		// The attempt only has to send; nothing answers it.
		_ = exec.CommandContext(ctx, "ip", "netns", "exec", "blocked-build", "bash", "-c", "timeout 1 bash -c '</dev/tcp/"+address+"/"+port+"'").Run()
	}
	connect("192.0.2.10", "80")
	connect("203.0.113.5", "443")
	connect("203.0.113.5", "443")
	connect("203.0.113.6", "8080")
	// A second watch keeps what the first one holds.
	if err := WatchBlocked(job, build); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBlocked(job)
	want := []BlockedDestination{{netip.MustParseAddr("203.0.113.5"), unix.IPPROTO_TCP, 443}, {netip.MustParseAddr("203.0.113.6"), unix.IPPROTO_TCP, 8080}}
	if err != nil || len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatal("blocked:", got, err)
	}
	if err := UnwatchBlocked(job); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadBlocked(job); err != nil || got != nil {
		t.Fatal("after unwatch:", got, err)
	}
}
