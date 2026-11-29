// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// EgressMethod reads the outbound-connection lists: the cluster's to anyone
// signed in, and with a workspace also that workspace's own to anyone who
// may read it. Changes are the management change configure-egress.
var EgressMethod = Method[control.EgressQuery, control.EgressView]{Name: "egress"}
