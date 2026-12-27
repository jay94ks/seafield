// SPDX-License-Identifier: Apache-2.0

package network

import (
	"fmt"
	"net/netip"

	"github.com/vishvananda/netlink"
)

// HostRoutes is every destination this host routes except the default, each
// with its device, for choosing a prefix that hides none of them.
func HostRoutes() ([]TakenPrefix, error) {
	routes, err := netlink.RouteList(nil, netlink.FAMILY_V4)
	if err != nil {
		return nil, err
	}
	var out []TakenPrefix
	for _, route := range routes {
		if route.Dst == nil {
			continue
		}
		bits, _ := route.Dst.Mask.Size()
		address, ok := netip.AddrFromSlice(route.Dst.IP)
		if !ok || bits == 0 {
			continue
		}
		holder := "a host route"
		if link, err := netlink.LinkByIndex(route.LinkIndex); err == nil {
			holder = fmt.Sprintf("a host route on %s", link.Attrs().Name)
		}
		out = append(out, TakenPrefix{netip.PrefixFrom(address.Unmap(), bits).Masked(), holder})
	}
	return out, nil
}
