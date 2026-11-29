// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net/netip"

	"github.com/vishvananda/netlink"
)

// egressFlowFilter matches a connection a container opened through the
// egress table (it carries EgressMark) from source to one of dests.
type egressFlowFilter struct {
	source netip.Addr
	dests  []netip.Prefix
}

func (f egressFlowFilter) MatchConntrackFlow(flow *netlink.ConntrackFlow) bool {
	if flow == nil || flow.Mark != EgressMark {
		return false
	}
	src, ok := netip.AddrFromSlice(flow.Forward.SrcIP)
	if !ok || src.Unmap() != f.source {
		return false
	}
	dst, ok := netip.AddrFromSlice(flow.Forward.DstIP)
	if !ok {
		return false
	}
	dst = dst.Unmap()
	for _, p := range f.dests {
		if p.Contains(dst) {
			return true
		}
	}
	return false
}

// DropEgressFlows removes the connections source opened through the
// egress table to dests, so a newly denied destination stops at once
// instead of when the connection ends. It returns how many were removed.
func DropEgressFlows(source netip.Addr, dests []netip.Prefix) (uint, error) {
	if !source.Is4() || len(dests) == 0 {
		return 0, nil
	}
	return netlink.ConntrackDeleteFilters(netlink.ConntrackTable, netlink.FAMILY_V4, egressFlowFilter{source: source, dests: dests})
}
