// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// A standalone container deployed again with the same content keeps its
// container; what is reported about it from then on belongs to the new deploy.
func TestStandaloneKeptContainerIsReadByItsNewestObservation(t *testing.T) {
	f, scope, task := standaloneNativeFixture(t, "fixed")
	q := uploadStandaloneCASPlan(t, f, scope, "debug", "keep-original", false)
	apps, _ := f.p.Apps(f.s)
	inventory, _ := apps.Inventory("tenant", scope)
	_, command := signedStandaloneCAS(t, f, "standalone-up", "keep-original", inventory.Revision(), f.s.Object(AppsKey).Revision, q, true)
	standaloneCASConnections(t, f, scope, 12)
	applyDownCAS(t, f, command, state.Applied)

	// The node's side of one stage of the new deploy.
	progress := func(key, action string, at uint64, change func(*deployment.Observation)) deployment.Observation {
		t.Helper()
		apps, _ := f.p.Apps(f.s)
		inventory, _ := apps.Inventory("tenant", scope)
		execution, _ := inventory.Execution()
		report := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: scope, Operation: execution.ActiveOperation(), Key: key, Action: action, Expected: inventory.Revision(), At: at, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("kept-%s-%d", action, f.s.Index())}
		var observation deployment.Observation
		if action == "observe" {
			stage, _ := execution.Stage(key)
			if !stage.Noop {
				t.Fatal("the same content did not keep", key)
			}
			for _, claim := range inventory.Claims() {
				if claim.Step.Key == key {
					observation = *claim.Observation
				}
			}
			if stage.Observation != nil {
				observation = *stage.Observation
			}
			observation.Plan, observation.Operation, observation.Command = execution.Blueprint().Digest(), execution.ActiveOperation(), state.Digest(*stage.Command)
			observation.At, observation.Sequence = at, observation.Sequence+1
			if change != nil {
				change(&observation)
			}
			observation.Signature = ed25519.Sign(f.node, deployment.ObservationBytes(observation))
			report.Observation = &observation
		}
		if StageReport(action) {
			report.Stage = f.p.StageDigest(f.s, report.Tenant, report.App, key)
		}
		report.Signature = ed25519.Sign(f.node, AppProgressBytes(report))
		command, err := report.Command()
		if err != nil {
			t.Fatal(err)
		}
		applyRestartCore(t, f, command, state.Applied)
		return observation
	}
	for _, key := range []string{deployment.ResourceKey("network-ref", "tenant", scope, "lan/node-a"), task} {
		progress(key, "prepare", 20, nil)
		progress(key, "observe", 20, nil)
	}
	exited := progress(task, "observe", 21, func(o *deployment.Observation) {
		o.Healthy, o.Exit = false, &engine.ContainerExit{Code: 255, StartedAt: o.StartedAt, FinishedAt: o.StartedAt + 1}
	})
	apps, _ = f.p.Apps(f.s)
	work := apps.StandaloneWork(exited.Owner, true)
	if len(work) != 1 || work[0].Target == nil || !work[0].Exited || work[0].ExitCode != 255 {
		t.Fatalf("the exit of the kept container is not seen: %+v", work)
	}

	// Its restart is planned, and planned again after a canceled start.
	restart := func(at int64, want state.Code) {
		t.Helper()
		report := standaloneReportCore(t, f, scope, "restart", "engine-stopped", at)
		report.Again = true
		report.Signature = ed25519.Sign(f.node, StandalonePolicyBytes(report))
		command, err := report.Command()
		if err != nil {
			t.Fatal(err)
		}
		applyRestartCore(t, f, command, want)
	}
	row := func() TaskRestartRecord {
		t.Helper()
		apps, _ := f.p.Apps(f.s)
		rows := apps.entries[appKey("tenant", scope)].TaskRestarts
		if len(rows) != 1 {
			t.Fatal("restart rows", len(rows))
		}
		return rows[0]
	}
	restart(25, state.Applied)
	r := row()
	control, err := r.InitialControl()
	if err != nil {
		t.Fatal(err)
	}
	control.Phase = checker.ControlCanceled
	canceled := TaskRestartReport{Schema: 1, Kind: "task-restart", Cluster: f.p.Cluster, Reporter: exited.Owner, Tenant: "tenant", App: scope, Operation: r.Operation(), Expected: r.Revision, RootRevision: f.s.Object(AppsKey).Revision, Epoch: f.s.ModuleEpoch(), At: 30, Control: control}
	canceled.Signature = ed25519.Sign(f.node, TaskRestartReportBytes(canceled))
	command, err = canceled.Command()
	if err != nil {
		t.Fatal(err)
	}
	applyRestartCore(t, f, command, state.Applied)
	restart(39, state.NotMet)
	restart(40, state.Applied)
	if r := row(); r.Tries != 1 || r.Control != nil {
		t.Fatal("the second try", r.Tries, r.Control)
	}
}
