// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// NodeSfcdLogsMethod reads one server's sfcd log ring
// (devel/design/diagnostics.md C1); it needs that server's
// diagnostics-read grant.
var NodeSfcdLogsMethod = Method[control.NodeSfcdLogsQuery, control.NodeSfcdLogsPage]{Name: "node-sfcd-logs"}
