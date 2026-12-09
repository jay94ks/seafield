// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"fmt"

	"github.com/jay94ks/seafield/internal/sfcp"
)

// CommonUnderlayMTU is the server network MTU a bridge plan assumes, the
// same 1500 the network commands assume for a TUN between servers.
const CommonUnderlayMTU = 1500

// BridgeMTU says whether a bridge's packets fit between its servers. It is
// computed from committed networks only and never stored: the plan of
// create and approve refuses a bridge that does not carry (tech lead
// 2026-12-07, lab B5: two mtu 1500 networks on two servers opened a bridge
// that could not send), and bridge list/show say why an open one does not.
type BridgeMTU struct {
	// A and B are the two networks' MTU (0: the network has no member).
	A, B int
	// Crosses: the two networks' members are not all on one server, so the
	// packets go through a TUN path between servers.
	Crosses bool
	// Need is the server network MTU that path needs (sfcp.TUNUnderlayMTU
	// of the larger MTU); 0 when it does not cross.
	Need int
}

// CheckBridgeMTU is the one calculation the CLI, the web and the resource
// view use. a and b are the two networks' members.
func CheckBridgeMTU(a, b []Network) BridgeMTU {
	m := BridgeMTU{A: networkMTU(a), B: networkMTU(b)}
	servers := map[string]bool{}
	for _, v := range append(append([]Network(nil), a...), b...) {
		servers[v.Node] = true
	}
	if len(servers) > 1 {
		m.Crosses = true
		m.Need = sfcp.TUNUnderlayMTU(max(m.A, m.B))
	}
	return m
}

// BridgeMTU of a bridge's two ends.
func (n Networks) BridgeMTU(b VirtualBridge) BridgeMTU {
	return CheckBridgeMTU(n.logicalMembers(b.A), n.logicalMembers(b.B))
}

func networkMTU(members []Network) int {
	for _, v := range members {
		if len(v.Pools) > 0 {
			return v.Pools[0].MTU
		}
	}
	return 0
}

// Carries: the two networks are on one server, or their TUN path fits a
// CommonUnderlayMTU server network.
func (m BridgeMTU) Carries() bool { return !m.Crosses || m.Need <= CommonUnderlayMTU }

// Fit is the largest network MTU a bridge between servers carries.
func (m BridgeMTU) Fit() int { return CommonUnderlayMTU - (sfcp.TUNUnderlayMTU(0)) }

// Reason says why the bridge does not carry ("" when it does).
func (m BridgeMTU) Reason() string {
	if m.Carries() {
		return ""
	}
	return fmt.Sprintf("network MTUs %d and %d need a server network MTU of at least %d between the servers, more than %d; set mtu %d or lower on both networks", m.A, m.B, m.Need, CommonUnderlayMTU, m.Fit())
}
