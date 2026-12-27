// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net"
	"net/netip"
	"os"
	"testing"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// A build's address goes to the next build. Every connection it opened
// through the egress table is dropped with its network, whatever the
// destination; other sources and unmarked connections stay.
func TestRealEgressFlowsOfAnAddressAreAllDropped(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("owned isolated network namespace required")
	}
	if current, err := os.Readlink("/proc/self/ns/net"); err != nil || current == host || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host mutation", err)
	}
	build, neighbor := netip.MustParseAddr("198.18.0.2"), netip.MustParseAddr("198.18.0.10")
	flow := func(source netip.Addr, to string, mark uint32, port uint16) *netlink.ConntrackFlow {
		destination := netip.MustParseAddr(to)
		return &netlink.ConntrackFlow{FamilyType: unix.AF_INET, Mark: mark, TimeOut: 120, ProtoInfo: &netlink.ProtoInfoTCP{State: 3}, Forward: netlink.IPTuple{SrcIP: net.IP(source.AsSlice()), DstIP: net.IP(destination.AsSlice()), SrcPort: port, DstPort: 443, Protocol: 6}, Reverse: netlink.IPTuple{SrcIP: net.IP(destination.AsSlice()), DstIP: net.IP(source.AsSlice()), SrcPort: 443, DstPort: port, Protocol: 6}}
	}
	for _, row := range []*netlink.ConntrackFlow{
		flow(build, "203.0.113.10", EgressMark, 40001),
		flow(build, "10.0.0.7", EgressMark, 40002),
		flow(build, "203.0.113.10", 0, 40003),
		flow(neighbor, "203.0.113.10", EgressMark, 40004),
	} {
		if err := netlink.ConntrackCreate(netlink.ConntrackTable, unix.AF_INET, row); err != nil {
			t.Fatal(err)
		}
	}
	dropped, err := DropEgressFlows(build, []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")})
	if err != nil || dropped != 2 {
		t.Fatal("dropped", dropped, err)
	}
	rows, err := netlink.ConntrackTableList(netlink.ConntrackTable, unix.AF_INET)
	if err != nil {
		t.Fatal(err)
	}
	left := map[uint16]bool{}
	for _, row := range rows {
		left[row.Forward.SrcPort] = true
	}
	if left[40001] || left[40002] || !left[40003] || !left[40004] {
		t.Fatal("left:", left)
	}
}
