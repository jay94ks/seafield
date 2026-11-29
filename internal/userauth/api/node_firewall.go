// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// NodeFirewallMethod reads or changes one server's own firewall chain. A
// system administrator only; it never goes through Raft
// (devel/proposals/node-firewall.md).
var NodeFirewallMethod = Method[control.NodeFirewallOp, control.NodeFirewallResult]{Name: "node-firewall"}
