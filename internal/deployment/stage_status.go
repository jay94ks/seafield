// SPDX-License-Identifier: Apache-2.0

package deployment

import "github.com/jay94ks/seafield/internal/cluster/state"

// StageStatus is one step's recorded outcome, for status text only (never
// admission): what an operator needs to see why a deploy is Failed.
type StageStatus struct {
	Key, Kind, Node string
	// Sent: the step's command was submitted. Noop: nothing to do (kept).
	Sent, Noop bool
	// ResultCode is the recorded outcome of the command (0 Applied); nil
	// while there is none.
	ResultCode   *uint8 `json:",omitempty"`
	ResultReason string `json:",omitempty"`
	// Failure is an owner observation's failure code (the Task cannot start).
	Failure string `json:",omitempty"`
}

// StageStatuses lists the stages that explain a deploy: the ones whose
// recorded result is not Applied or whose observation names a failure first,
// then the ones that have been sent but have no result, up to limit.
func (e Execution) StageStatuses(limit int) []StageStatus {
	var failed, open []StageStatus
	for i, s := range e.d.Stages {
		step := e.d.Plan.Steps[i]
		row := StageStatus{Key: s.Key, Kind: step.Kind, Node: step.Node, Sent: s.Command != nil, Noop: s.Noop}
		if s.Result != nil {
			code := uint8(s.Result.Code)
			row.ResultCode, row.ResultReason = &code, s.Result.Reason
		}
		if s.Observation != nil {
			row.Failure = s.Observation.Failure
		}
		switch {
		case s.Result != nil && s.Result.Code != state.Applied || row.Failure != "":
			failed = append(failed, row)
		case row.Sent && s.Result == nil && !s.Noop:
			open = append(open, row)
		}
	}
	out := append(failed, open...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// StageDetail is one Task or inputs stage's recorded command and result, for
// status text only (never admission): enough to see which generation and
// revision a deploy left a Task at.
type StageDetail struct {
	Key, Kind string
	Sent      bool
	Noop      bool
	// Renew and Expected are the command's: a new generation, or the object
	// revision it must find.
	Renew    bool   `json:",omitempty"`
	Expected uint64 `json:",omitempty"`
	// ResultCode, ResultGeneration and ResultRevision are the recorded result.
	ResultCode       *uint8 `json:",omitempty"`
	ResultGeneration uint64 `json:",omitempty"`
	ResultRevision   uint64 `json:",omitempty"`
	// Previous is the original generation held until the replacement closes.
	PreviousGeneration uint64 `json:",omitempty"`
	PreviousRevision   uint64 `json:",omitempty"`
}

// StageDetails lists every Task and inputs stage of the execution.
func (e Execution) StageDetails() []StageDetail {
	var out []StageDetail
	for i, s := range e.d.Stages {
		step := e.d.Plan.Steps[i]
		if step.Kind != "task" && step.Kind != "inputs" {
			continue
		}
		row := StageDetail{Key: s.Key, Kind: step.Kind, Sent: s.Command != nil, Noop: s.Noop}
		if s.Command != nil {
			row.Renew, row.Expected = s.Command.Renew, s.Command.Expected
		}
		if s.Result != nil {
			code := uint8(s.Result.Code)
			row.ResultCode, row.ResultGeneration, row.ResultRevision = &code, s.Result.Generation, s.Result.Revision
		}
		if s.Previous != nil {
			row.PreviousGeneration, row.PreviousRevision = s.Previous.Result.Generation, s.Previous.Result.Revision
		}
		out = append(out, row)
	}
	return out
}
