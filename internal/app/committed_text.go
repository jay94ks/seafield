// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// committedText is a leader's answer to a report as text for a log line or an
// error: the result code by name, its reason and the log position. Printing
// the struct with %v gave `&{{ 2 0 0 0} 41 3}`, which names nothing.
func committedText(c *cluster.Committed) string {
	if c == nil {
		return "the leader committed nothing"
	}
	name := fmt.Sprintf("code-%d", uint8(c.Result.Code))
	switch c.Result.Code {
	case state.Applied:
		name = "applied"
	case state.ConditionFailed:
		name = "condition-failed (the state changed since the report was built)"
	case state.Invalid:
		name = "invalid"
	case state.RequestConflict:
		name = "request-conflict"
	case state.Forbidden:
		name = "forbidden"
	case state.Expired:
		name = "expired"
	case state.LedgerFull:
		name = "ledger-full"
	}
	text := fmt.Sprintf("leader answered %s at raft index %d term %d", name, c.RaftIndex, c.Term)
	if c.Result.Index != 0 {
		text += fmt.Sprintf(", command index %d", c.Result.Index)
	}
	if c.Result.Reason != "" {
		text += ": " + c.Result.Reason
	}
	return text
}
