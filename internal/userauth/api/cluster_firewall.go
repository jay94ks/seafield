// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// ClusterFirewallMethod reads the committed cluster firewall: the default
// policy and the shared rules every managed server applies under its own.
// A system administrator only. Changes are the management change
// set-cluster-firewall.
var ClusterFirewallMethod = Method[control.ClusterFirewallQuery, control.ClusterFirewallView]{Name: "cluster-firewall"}
