// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// The code outlives a report that did not arrive: every later pass still has
// it, until the stage has a result.
func TestRefusalIsKeptUntilTheStageHasAResult(t *testing.T) {
	r := &Runtime{}
	cmd := state.Command{Actor: "a", RequestID: "1", Key: "workload/task/t/a/web", Value: "v"}
	r.rememberRefusal(cmd, state.ConditionFailed)
	for range 2 {
		if code, ok := r.refusalOf(cmd); !ok || code != state.ConditionFailed {
			t.Fatal(code, ok)
		}
	}
	other := cmd
	other.RequestID = "2"
	if _, ok := r.refusalOf(other); ok {
		t.Fatal("another command shares the refusal")
	}
	r.forgetRefusal(&cmd)
	if _, ok := r.refusalOf(cmd); ok {
		t.Fatal("kept past the result")
	}
}

func TestRefusalIsDroppedOnceNothingHoldsTheCommand(t *testing.T) {
	r := &Runtime{}
	held := state.Command{Actor: "a", RequestID: "1", Key: "workload/task/t/a/web", Value: "v"}
	gone := held
	gone.RequestID = "2"
	r.rememberRefusal(held, state.ConditionFailed)
	r.rememberRefusal(gone, state.ConditionFailed)
	r.keepRefusals(map[[32]byte]bool{state.Digest(held): true})
	if _, ok := r.refusalOf(held); !ok {
		t.Fatal("dropped a held command")
	}
	if _, ok := r.refusalOf(gone); ok {
		t.Fatal("kept a command nothing holds")
	}
}

// The owner asks once for a command it has no answer for, waits longer before
// asking again, and leaves a command it already resent to the operator.
func TestResendIsAskedOnceAndThenWaits(t *testing.T) {
	r := &Runtime{}
	cmd := state.Command{Actor: "a", RequestID: "1", Key: "workload/task/t/a/web", Value: "v"}
	stage := deployment.StageRecord{Command: &cmd, Journal: reconcile.State{Pending: &reconcile.Operation{Phase: reconcile.RecoveryRequired}}}
	if !r.resendDue(deployment.Execution{}, stage) || r.resendDue(deployment.Execution{}, stage) {
		t.Fatal("not asked exactly once")
	}
	r.forgetRefusal(&cmd)
	stage.Replay = &deployment.MutationReplay{Request: "resent", Dispatched: true}
	if r.resendDue(deployment.Execution{}, stage) {
		t.Fatal("resent a second time")
	}
}
