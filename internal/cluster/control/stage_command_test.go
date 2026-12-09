// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"
)

// StageCommand reads the same binding Stage copies out, and a reader that
// writes through it leaves the execution as it was.
func TestStageCommandMatchesStage(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "docker")
	a, err := f.p.readOnlyApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, entry := range a.entries {
		e, ok := entry.Inventory.Execution()
		if !ok {
			continue
		}
		for _, step := range e.Steps() {
			full, ok1 := e.Stage(step.Key)
			view, ok2 := e.StageCommand(step.Key)
			if ok1 != ok2 || (full.Command == nil) != (view.Command == nil) || (full.Result == nil) != (view.Result == nil) || (full.Journal.Pending == nil) == view.HasPending {
				t.Fatalf("%s: stage %+v view %+v", step.Key, full, view)
			}
			if full.Command != nil && *full.Command != *view.Command || full.Result != nil && *full.Result != *view.Result || view.HasPending && full.Journal.Pending.Phase != view.Pending {
				t.Fatalf("%s: stage %+v view %+v", step.Key, full, view)
			}
			if view.Command != nil {
				seen++
				view.Command.Value = "changed"
				if again, _ := e.StageCommand(step.Key); again.Command.Value == "changed" {
					t.Fatal("StageCommand handed out the execution's own command")
				}
			}
		}
	}
	if seen == 0 {
		t.Fatal("fixture has no stage commands")
	}
}
