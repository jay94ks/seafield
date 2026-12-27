// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

func exitedAppTaskFixture(t *testing.T) (*backupCoreFixture, deployment.Observation, AppTaskWork) {
	t.Helper()
	f, o, _ := restartCoreFixture(t)
	o.Exit = &engine.ContainerExit{Code: 137, StartedAt: o.StartedAt, FinishedAt: o.StartedAt + 1_000_000_000}
	o.Healthy = false
	if finished := uint64(o.Exit.FinishedAt / 1_000_000_000); o.At < finished {
		o.At = finished
	}
	o.Sequence++
	o.Signature = ed25519.Sign(f.node, deployment.ObservationBytes(o))
	managedDNSTaskCoreProgress(t, f, "source-app", "observe", o.Key, &o)
	apps, err := f.p.ReadApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	work := apps.AppTaskWork(o.Owner)
	if len(work) != 1 || !work[0].Exited || work[0].Target.NativeID != o.Native {
		t.Fatal("app task work", work)
	}
	return f, o, work[0]
}

func appTaskPolicyCommand(t *testing.T, f *backupCoreFixture, w AppTaskWork, at int64) state.Command {
	t.Helper()
	q := AppTaskPolicyReport{Schema: 1, Kind: "app-task-policy", Action: "restart", Reason: "engine-stopped", Tenant: w.Tenant, App: w.App, Cluster: f.p.Cluster, Reporter: w.Target.Owner, Registration: w.Registration, Target: w.Target, RootRevision: f.s.Object(AppsKey).Revision, Expected: f.s.Object(AppsKey).Revision, Epoch: f.s.ModuleEpoch(), At: at}
	q.Signature = ed25519.Sign(f.node, AppTaskPolicyBytes(q))
	cmd, err := q.Command()
	if err != nil {
		t.Fatal(err)
	}
	return cmd
}

// The engine stopped an app Task: the owner's report adds one Start row on
// the ordinary task restart path; the same stop reported again adds none.
func TestAppTaskPolicyRestartsAnEngineStoppedTaskOnce(t *testing.T) {
	f, _, w := exitedAppTaskFixture(t)
	cmd := appTaskPolicyCommand(t, f, w, 20)
	if !cmd.Features.Empty() {
		t.Fatal("report names a baseline feature")
	}
	applyRestartCore(t, f, cmd, state.Applied)
	apps, err := f.p.ReadApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	rows := apps.TaskRestarts(w.Target.Owner)
	if len(rows) != 1 || rows[0].AppPolicy == nil || rows[0].Plan.Action != checker.StartContainer || rows[0].Plan.Container != w.Target || !apps.TaskRestartPending(w.Target.Owner, w.Target.Instance) {
		t.Fatal("engine-stopped restart row", rows)
	}
	if _, err = rows[0].InitialControl(); err != nil {
		t.Fatal(err)
	}
	if apps.TaskRestartStatus(w.Tenant, w.App, rows[0].Operation()) == nil {
		t.Fatal("row not found by its operation")
	}
	initial, _ := rows[0].InitialControl()
	permit, err := f.p.TaskRestartPermit(f.s, w.Target.Owner, TaskRestartPermitRequest{Tenant: w.Tenant, App: w.App, Operation: rows[0].Operation(), Request: initial.RequestDigest})
	if err != nil || !permit.Allowed {
		t.Fatal("engine-stopped restart not permitted", permit, err)
	}
	applyRestartCore(t, f, appTaskPolicyCommand(t, f, w, 21), state.TaskRestartPending)
}

// A changed identity or an app that no longer wants the Task refuses, with
// its own code.
func TestAppTaskPolicyRefusesChangedIdentityAndUnwantedTask(t *testing.T) {
	f, _, w := exitedAppTaskFixture(t)
	other := w
	other.App = "missing-app"
	other.Target.App = "missing-app"
	applyRestartCore(t, f, appTaskPolicyCommand(t, f, other, 20), state.TaskNotDesiredRunning)
	for _, change := range []func(*AppTaskWork){
		func(w *AppTaskWork) { w.Target.NativeID = "other" + w.Target.NativeID[5:] },
		func(w *AppTaskWork) { w.Target.StartedAt = "2001-01-01T00:00:00Z" },
		func(w *AppTaskWork) { w.Target.Generation++; w.Target.Revision++ },
	} {
		changed := w
		change(&changed)
		want := state.TaskIdentityChanged
		if changed.Target.Generation != w.Target.Generation {
			want = state.TaskNotDesiredRunning // no claim of that generation
		}
		applyRestartCore(t, f, appTaskPolicyCommand(t, f, changed, 20), want)
	}
}

// A running Task is not restarted.
func TestAppTaskPolicyRefusesARunningTask(t *testing.T) {
	f, o, _ := restartCoreFixture(t)
	apps, err := f.p.ReadApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	work := apps.AppTaskWork(o.Owner)
	if len(work) != 1 || work[0].Exited {
		t.Fatal("app task work", work)
	}
	applyRestartCore(t, f, appTaskPolicyCommand(t, f, work[0], 20), state.TaskIdentityChanged)
}

// A canceled start of a stop is planned again after 10 s,
// then 20 s, replacing the failed row. All of it is in the Raft row, so another
// leader decides the same.
func TestAppTaskStartThatFailedIsPlannedAgain(t *testing.T) {
	f, o, w := exitedAppTaskFixture(t)
	report := func(at int64) state.Command {
		q := AppTaskPolicyReport{Schema: 1, Kind: "app-task-policy", Action: "restart", Reason: "engine-stopped", Tenant: w.Tenant, App: w.App, Cluster: f.p.Cluster, Reporter: w.Target.Owner, Registration: w.Registration, Target: w.Target, RootRevision: f.s.Object(AppsKey).Revision, Expected: f.s.Object(AppsKey).Revision, Epoch: f.s.ModuleEpoch(), At: at}
		q.Signature = ed25519.Sign(f.node, AppTaskPolicyBytes(q))
		cmd, err := q.Command()
		if err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	row := func() TaskRestartRecord {
		apps, err := f.p.ReadApps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		var out []TaskRestartRecord
		for _, e := range apps.each() {
			out = append(out, e.TaskRestarts...)
		}
		if len(out) != 1 {
			t.Fatal("rows", len(out))
		}
		return out[0]
	}
	cancel := func(at uint64) {
		r := row()
		control, err := r.InitialControl()
		if err != nil {
			t.Fatal(err)
		}
		control.Phase = checker.ControlCanceled
		q := TaskRestartReport{Schema: 1, Kind: "task-restart", Cluster: f.p.Cluster, Reporter: o.Owner, Tenant: w.Tenant, App: w.App, Operation: r.Operation(), Expected: r.Revision, RootRevision: f.s.Object(AppsKey).Revision, Epoch: f.s.ModuleEpoch(), At: at, Control: control, Failure: "start refused"}
		q.Signature = ed25519.Sign(f.node, TaskRestartReportBytes(q))
		cmd, err := q.Command()
		if err != nil {
			t.Fatal(err)
		}
		applyRestartCore(t, f, cmd, state.Applied)
	}
	applyRestartCore(t, f, report(20), state.Applied)
	applyRestartCore(t, f, report(21), state.TaskRestartPending) // still running
	cancel(30)
	applyRestartCore(t, f, report(39), state.TaskRestartPending)
	applyRestartCore(t, f, report(40), state.Applied)
	if r := row(); r.Tries != 1 || r.Failure != "start refused" || r.Control != nil {
		t.Fatal("the second try", r.Tries, r.Failure, r.Control)
	}
	cancel(50)
	applyRestartCore(t, f, report(69), state.TaskRestartPending)
	applyRestartCore(t, f, report(70), state.Applied)
	if AppStartDelay(0) != 10 || AppStartDelay(4) != 160 || AppStartDelay(5) != 300 || AppStartDelay(255) != 300 {
		t.Fatal("delays")
	}
}
