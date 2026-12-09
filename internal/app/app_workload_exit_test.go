// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/workload"
)

// A failed restart turns the same run's exit into 128; the signed code (0,
// or 255 as on lab jay4) stays. Another code, a new run, or no earlier exit
// takes the Engine's.
func TestKeepSignedExitForSameRun(t *testing.T) {
	signed := engine.ContainerExit{Code: 0, StartedAt: 10, FinishedAt: 20}
	rewritten := engine.ContainerExit{Code: 128, StartedAt: 10, FinishedAt: 20}
	stage := deployment.StageRecord{Observation: &deployment.Observation{Exit: &signed}}
	got := keepSignedExit(stage, workload.ContainerStatus{Exit: &rewritten})
	if got.Exit == nil || *got.Exit != signed || got.Exit == stage.Observation.Exit {
		t.Fatal("same run's signed exit was replaced", got.Exit)
	}
	newer := engine.ContainerExit{Code: 137, StartedAt: 30, FinishedAt: 40}
	if got = keepSignedExit(stage, workload.ContainerStatus{Exit: &newer}); *got.Exit != newer {
		t.Fatal("a new run kept the old exit", got.Exit)
	}
	other := engine.ContainerExit{Code: 1, StartedAt: 10, FinishedAt: 20}
	if got = keepSignedExit(stage, workload.ContainerStatus{Exit: &other}); *got.Exit != other {
		t.Fatal("a change other than the rewrite to 128 was hidden", got.Exit)
	}
	lost := engine.ContainerExit{Code: 255, StartedAt: 10, FinishedAt: 20}
	lostStage := deployment.StageRecord{Observation: &deployment.Observation{Exit: &lost}}
	if got = keepSignedExit(lostStage, workload.ContainerStatus{Exit: &rewritten}); *got.Exit != lost {
		t.Fatal("same run's signed 255 was replaced by the rewrite to 128", got.Exit)
	}
	if got = keepSignedExit(deployment.StageRecord{}, workload.ContainerStatus{Exit: &rewritten}); *got.Exit != rewritten {
		t.Fatal("no earlier observation changed the exit", got.Exit)
	}
	if got = keepSignedExit(stage, workload.ContainerStatus{Running: true}); got.Exit != nil {
		t.Fatal("a running task gained an exit")
	}
}
