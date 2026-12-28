// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// The values of the current generation are the restore's to write unless an
// inputs step of the deploy writes them.
func TestWrittenByStepOnlyForAnInputsStepOfThatGeneration(t *testing.T) {
	const task, inputs = "workload/task/shop/web/shell", "workload/inputs/shop/web/shell"
	object := func(string) state.Object { return state.Object{Present: true, Generation: 7} }
	step := func(kind, key string) []appWorkload {
		return []appWorkload{{step: deployment.Step{Kind: kind, Key: key}}}
	}
	for name, c := range map[string]struct {
		works      []appWorkload
		generation uint64
		written    bool
	}{
		"the deploy has not reached it": {nil, 7, false},
		"only its task step runs":       {step("task", task), 7, false},
		"its inputs step runs":          {step("inputs", inputs), 7, true},
		"the step writes a newer one":   {step("inputs", inputs), 6, false},
		"another service's step":        {step("inputs", inputs+"x"), 7, false},
	} {
		if got := writtenByStep(c.works, object, task, c.generation); got != c.written {
			t.Errorf("%s: written %v", name, got)
		}
	}
}
