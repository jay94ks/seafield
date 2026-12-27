// SPDX-License-Identifier: Apache-2.0

package observability

import (
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// MaxStartTries bounds the rows of one host report.
const MaxStartTries = 16

// MaxStartTryWhy bounds StartTry.Why, in bytes.
const MaxStartTryWhy = 512

// StartTries are the containers of this server that the engine stopped and
// sfcd has started again since (buildinfo.AppStartTriesV1). Total counts all
// of them; Rows holds at most MaxStartTries, handed-over ones first, then the
// ones whose next try is soonest.
type StartTries struct {
	Total int
	Rows  []StartTry
}

// StartTry is one of them: Task is the instance key, Tries the starts so far,
// Next the next moment one is due (Unix seconds, 0 for none).
type StartTry struct {
	Tenant, App, Task, Node string
	Tries                   uint8
	Next                    uint64 `json:",omitempty"`
	HandedOver              bool   `json:",omitempty"`
	// WaitingSince and Waits (app/service) are set while the start waits
	// (buildinfo.AppWaitForV1).
	WaitingSince uint64   `json:",omitempty"`
	Waits        []string `json:",omitempty"`
	// Why is what the exit check said, Stopped that it stays stopped by it
	// (buildinfo.AppExitCheckV1).
	Why     string `json:",omitempty"`
	Stopped bool   `json:",omitempty"`
	// Unanswered is the service (app/service) a waiting exit check had no
	// answer from (buildinfo.AppExitCheckV1).
	Unanswered string `json:",omitempty"`
	// Taken says the web took this hand-over over (buildinfo.MemberWebDaemonV1).
	Taken bool `json:",omitempty"`
}

func (s StartTries) valid() bool {
	if len(s.Rows) > MaxStartTries || s.Total < len(s.Rows) {
		return false
	}
	for _, r := range s.Rows {
		if !lifecycle.ValidID(r.Tenant) || !lifecycle.ValidID(r.App) || !lifecycle.ValidID(r.Node) || r.Task == "" || len(r.Task) > 512 || r.Tries > 3 || len(r.Why) > MaxStartTryWhy || len(r.Unanswered) > 160 || len(r.Waits) > 8 || slices.ContainsFunc(r.Waits, func(w string) bool { return w == "" || len(w) > 160 }) {
			return false
		}
	}
	return true
}
