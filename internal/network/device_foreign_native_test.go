// SPDX-License-Identifier: Apache-2.0

package network

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/vishvananda/netlink"
)

// An idle sfc TUN or bridge that no journal names (an earlier identity of
// this server: lab 2026-12-01 jay1 to jay1b) is removed; an owned one, a
// bridge with a port and other devices stay. Owned network namespace only.
func TestRealBoundaryRemoveIdleForeignDevices(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("owned isolated network namespace required")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || current == host || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host nft mutation", err)
	}
	tun := func(name string) {
		t.Helper()
		link := &netlink.Tuntap{LinkAttrs: netlink.LinkAttrs{Name: name}, Mode: netlink.TUNTAP_MODE_TUN, Flags: netlink.TUNTAP_DEFAULTS}
		if err := netlink.LinkAdd(link); err != nil {
			t.Fatal(err)
		}
		if err := netlink.LinkSetAlias(link, tunnelAliasPrefix+name); err != nil {
			t.Fatal(err)
		}
	}
	bridge := func(name string) *netlink.Bridge {
		t.Helper()
		link := &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: name}}
		if err := netlink.LinkAdd(link); err != nil {
			t.Fatal(err)
		}
		return link
	}
	tun("mt0000000000a1")            // owned
	tun("mt0000000000b2")            // foreign, idle
	bridge("md0000000000c3")         // foreign, idle
	used := bridge("md0000000000d4") // foreign, has a port
	port := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "sfctestport0"}, PeerName: "sfctestport1"}
	if err := netlink.LinkAdd(port); err != nil {
		t.Fatal(err)
	}
	if err := netlink.LinkSetMaster(port, used); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, name := range []string{"mt0000000000a1", "md0000000000d4", "sfctestport0"} {
			if link, err := netlink.LinkByName(name); err == nil {
				_ = netlink.LinkDel(link)
			}
		}
	}()
	// TUN only: the bridges stay, and the removal is recorded first.
	var recorded []RemovedDevice
	record := func(d RemovedDevice) error { recorded = append(recorded, d); return nil }
	// A TUN a process holds has a carrier: its sfcd still runs, and it stays.
	held := &netlink.Tuntap{LinkAttrs: netlink.LinkAttrs{Name: "mt0000000000e5"}, Mode: netlink.TUNTAP_MODE_TUN, Flags: netlink.TUNTAP_NO_PI | netlink.TUNTAP_ONE_QUEUE, Queues: 1}
	if err := netlink.LinkAdd(held); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, f := range held.Fds {
			_ = f.Close()
		}
		_ = netlink.LinkDel(held)
	}()
	if err := netlink.LinkSetAlias(held, tunnelAliasPrefix+"held"); err != nil {
		t.Fatal(err)
	}
	if err := netlink.LinkSetUp(held); err != nil {
		t.Fatal(err)
	}
	removed, stillHeld, err := RemoveIdleForeignDevices(func() map[string]bool { return map[string]bool{"mt0000000000a1": true} }, true, record)
	if err != nil || len(stillHeld) != 1 || !strings.HasPrefix(stillHeld[0], "mt0000000000e5 ") || !slices.Equal(removed, []string{"mt0000000000b2"}) || len(recorded) != 1 || recorded[0].Name != "mt0000000000b2" || recorded[0].Alias != tunnelAliasPrefix+"mt0000000000b2" {
		t.Fatal(removed, recorded, err)
	}
	removed, kept, err := RemoveIdleForeignDevices(func() map[string]bool { return map[string]bool{"mt0000000000a1": true} }, false, nil)
	if err != nil || !slices.Equal(removed, []string{"md0000000000c3"}) || len(kept) != 2 || kept[0][:14] != "md0000000000d4" {
		t.Fatal(removed, kept, err)
	}
	for _, name := range []string{"mt0000000000a1", "md0000000000d4", "sfctestport0"} {
		if _, err := netlink.LinkByName(name); err != nil {
			t.Fatal("removed", name, err)
		}
	}
	if removed, _, err = RemoveIdleForeignDevices(func() map[string]bool { return map[string]bool{"mt0000000000a1": true} }, false, nil); err != nil || removed != nil {
		t.Fatal("second pass", removed, err)
	}
}
