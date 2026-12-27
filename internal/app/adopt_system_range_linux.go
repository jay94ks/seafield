// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"

	"github.com/vishvananda/netlink"
)

// hostBridges maps each bridge device to its IPv4 addresses with their
// prefix lengths.
func hostBridges() (map[string][]netip.Prefix, error) {
	links, err := netlink.LinkList()
	if err != nil {
		return nil, err
	}
	out := map[string][]netip.Prefix{}
	for _, link := range links {
		if link.Type() != "bridge" {
			continue
		}
		addresses, err := netlink.AddrList(link, netlink.FAMILY_V4)
		if err != nil {
			return nil, err
		}
		name := link.Attrs().Name
		for _, a := range addresses {
			if a.IPNet == nil {
				continue
			}
			ip, ok := netip.AddrFromSlice(a.IP)
			if !ok {
				continue
			}
			bits, _ := a.Mask.Size()
			out[name] = append(out[name], netip.PrefixFrom(ip.Unmap(), bits))
		}
	}
	return out, nil
}
