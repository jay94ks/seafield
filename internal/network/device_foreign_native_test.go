// SPDX-License-Identifier: Apache-2.0

package network

import (
	"os"
	"slices"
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
	removed, kept, err := RemoveIdleForeignDevices(func() map[string]bool { return map[string]bool{"mt0000000000a1": true} })
	if err != nil || !slices.Equal(removed, []string{"md0000000000c3", "mt0000000000b2"}) || len(kept) != 1 || kept[0][:14] != "md0000000000d4" {
		t.Fatal(removed, kept, err)
	}
	for _, name := range []string{"mt0000000000a1", "md0000000000d4", "sfctestport0"} {
		if _, err := netlink.LinkByName(name); err != nil {
			t.Fatal("removed", name, err)
		}
	}
	if removed, _, err = RemoveIdleForeignDevices(func() map[string]bool { return map[string]bool{"mt0000000000a1": true} }); err != nil || removed != nil {
		t.Fatal("second pass", removed, err)
	}
}
