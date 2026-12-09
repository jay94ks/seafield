// SPDX-License-Identifier: Apache-2.0

package api

import (
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// LifecycleTrialQuery is the header of one trial run of a lifecycle script
// (`lifecycle-trial`): the script runs once against a running Task of the
// service (Instance is a Task key; empty picks the first running Task) and
// only its result comes back. The source follows as input frames after
// "continue" (Input is its length and digest). It needs ManageServices.
type LifecycleTrialQuery struct {
	Tenant, App, Service string
	Instance             string `json:",omitempty"`
	Phase                contract.Phase
	Parameters           map[string]string `json:",omitempty"`
	Input                ServiceCallInput
}

func (q LifecycleTrialQuery) Valid() bool {
	switch q.Phase {
	case contract.Startup, contract.Readiness, contract.Liveness, contract.Shutdown:
	default:
		return false
	}
	return q.Tenant != "" && q.App != "" && q.Service != "" && len(q.Instance) <= 512 && len(q.Parameters) <= 64 &&
		q.Input.Length > 0 && q.Input.Length <= checker.MaxScriptBytes && q.Input.Digest != ([32]byte{})
}

// LifecycleTrialResult is what a trial run reports. Status is pass, fail or
// unknown; Reason says why (for unknown also lifecycle-disabled,
// no-running-task, task-not-running, check-busy, output-exceeded, ...).
// Console is the script's console output, cut at the tenant's OutputBytes
// (ConsoleTruncated).
type LifecycleTrialResult struct {
	Status           contract.Status
	Reason           string `json:",omitempty"`
	Node             string `json:",omitempty"`
	Instance         string `json:",omitempty"`
	DurationMS       int64
	Console          string `json:",omitempty"`
	ConsoleTruncated bool   `json:",omitempty"`
}

func (r LifecycleTrialResult) Valid() bool {
	return (r.Status == contract.Pass || r.Status == contract.Fail || r.Status == contract.Unknown) && r.DurationMS >= 0 && len(r.Console) <= 1<<20
}

var LifecycleTrialMethod = Method[LifecycleTrialQuery, LifecycleTrialResult]{Name: "lifecycle-trial"}
