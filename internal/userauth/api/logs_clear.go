// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// LogsClearMethod clears stored container logs for an app or standalone
// selection on every server that keeps them, without touching the
// containers. The server it reaches passes it to each member server, which
// checks Deploy on its own state and clears its own log store; there is no
// Raft command (devel/proposals/seafield-log-clear.md).
var LogsClearMethod = Method[control.LogsClear, control.LogsClearReply]{Name: "logs-clear"}

// StoredLogsMethod lists what the servers' log stores keep for an
// app or standalone selection, including logs of containers that are gone.
// A server that is down cannot be read; there are no copies elsewhere.
var StoredLogsMethod = Method[control.StoredLogsQuery, control.StoredLogsReply]{Name: "stored-logs"}
