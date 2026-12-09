// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
)

// After a refused restart the Engine keeps the container exited with
// State.Error set until a Start succeeds. Maintenance of the Applied Task
// settles on the last run's exit instead of reporting a pending operation on
// every pass.
func TestMaintenanceSettlesExitAfterFailedStart(t *testing.T) {
	for _, failed := range []bool{false, true} {
		f := makeStartFixture(t)
		owner := strings.Repeat("a", 64)
		f.engine.Owner = "cluster/" + owner
		f.spec.Node = f.engine.Owner
		raw, _ := json.Marshal(f.spec)
		f.op.Target.Spec = string(raw)
		id, err := f.engine.Identity("container", "task", f.op.Target)
		if err != nil {
			t.Fatal(err)
		}
		f.native.Name, f.native.Config.Labels = "/"+id.Name, id.Labels
		f.native.State = &container.State{Status: container.StateExited, ExitCode: 143, StartedAt: "2026-11-30T13:35:32.02435155Z", FinishedAt: "2026-11-30T21:24:17.293895684Z"}
		if failed {
			f.native.State.Error = "runc create failed: container with given ID already exists"
			f.native.State.ExitCode = 128
		}
		m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, f.bridge)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = m.Close() })
		if err = m.Desired("task", 1, 1, &f.spec, 8); err != nil {
			t.Fatal(err)
		}
		if err = m.journal.Step(context.Background(), "task", readProbeAppliedFixture{}); err != nil {
			t.Fatal(err)
		}
		if err = m.Step(context.Background(), "task"); err != nil || f.starts != 0 {
			t.Fatal("exited Task did not settle without a Start", failed, f.starts, err)
		}
		status, err := m.Status(context.Background(), "task")
		if err != nil || status.Running || !status.Startable || status.Exit == nil || status.Exit.Code != f.native.State.ExitCode {
			t.Fatal("last run's exit not reported", failed, status.Exit, err)
		}
	}
}
