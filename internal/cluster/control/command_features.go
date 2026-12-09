// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// CommandFeatures is the X10 features signed operation op uses; sfcd writes
// them into the operation's Raft entry (state.Command.Features) before
// submitting it. The 0.1.0 baseline (buildinfo.Baseline) is never named, so
// a 0.1.0 operation uses none unless its change writes a Routable kind newer
// than the baseline. s and cluster are kept for features that depend on the
// state and members at submission.
func (p Policy) CommandFeatures(op UserOperation, s state.State, cluster buildinfo.Features) (buildinfo.Features, error) {
	return commandFeatures(op)
}

// LookupOperationResult finds the receipt of user operation op, whose
// unsigned command is command. Features join the ledger digest, and the
// ones sfcd wrote depend on the state and members at submission
// (CommandFeatures), so a lookup tries each set the entry may have
// carried: none or the change's own.
func (p Policy) LookupOperationResult(s state.State, op UserOperation, command state.Command) (state.Result, bool) {
	candidates := []buildinfo.Features{{}}
	if own, err := commandFeatures(op); err == nil {
		candidates = append(candidates, own)
	}
	for i, f := range candidates {
		if slices.Contains(candidates[:i], f) {
			continue
		}
		command.Features = f
		if r, ok := s.LookupResult(command); ok {
			return r, true
		}
	}
	return state.Result{}, false
}
