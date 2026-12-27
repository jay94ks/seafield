// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/workload"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

const replicaTaskKey = "workload/task/tenant/app/web/node-a/r2"

// A failed check of a replica is kept with its failure event, and the replica's
// runs are listed like those of any Task.
func TestFailedCheckOfAReplicaIsKept(t *testing.T) {
	point, clusterID, owner := checkerObservationFixture(t, checker.Dispatched)
	point.Task.Key = replicaTaskKey
	definition := point.Checkpoint.Definition
	definition.Request.Targets[0].TaskKey = replicaTaskKey
	started := time.Now().Add(-time.Minute).UnixMilli()
	machine, err := checker.New(definition, started)
	if err != nil {
		t.Fatal(err)
	}
	machine, run, err := machine.Plan(started)
	if err != nil {
		t.Fatal(err)
	}
	if machine, err = machine.Dispatch(run.Request.RunID); err != nil {
		t.Fatal(err)
	}
	machine, _, err = machine.Finish(checker.Completion{RunID: run.Request.RunID, RequestDigest: run.RequestDigest, Result: contract.Result{Schema: 1, Status: contract.Fail, Reason: "down"}, At: started + 1, HelperExited: true, ProbesClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	point.Checkpoint = machine.Checkpoint()
	point.Diagnostic = &checkerRunDiagnostic{Phase: "script-run"}

	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(filepath.Join(t.TempDir(), "observations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	events, err := eventlog.Open(db, clusterID, "node-a", self)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: &identity.Identity{Public: owner}, controlPolicy: control.Policy{Cluster: clusterID}, reports: db, events: events, engine: &cluster.Engine{}, checkers: checkerState{observationSizes: map[string]int{}}}
	if err := r.saveCheckerObservation(point); err != nil {
		t.Fatal(err)
	}
	runs, total, err := r.taskCheckerRuns(point.Task)
	if err != nil || total != 1 || len(runs) != 1 || runs[0].Status != string(contract.Fail) {
		t.Fatal(runs, total, err)
	}
}

const otherReplicaTaskKey = "workload/task/tenant/app/web/node-a/r1"

// replicaFixture is the fixture's row for the Task key, with its run finished
// by status ("" leaves the run as the fixture planned it).
func replicaFixture(t *testing.T, key string, phase checker.RunPhase, status contract.Status) (checkerObservation, [32]byte, [32]byte) {
	t.Helper()
	point, clusterID, owner := checkerObservationFixture(t, phase)
	definition := point.Checkpoint.Definition
	definition.Request.Targets[0].TaskKey, definition.Timing.Retries = key, 3
	point.Task.Key = key
	at := time.Now().Add(-time.Minute).UnixMilli()
	machine, err := checker.New(definition, at)
	if err != nil {
		t.Fatal(err)
	}
	machine, run, err := machine.Plan(at)
	if err != nil {
		t.Fatal(err)
	}
	if phase == checker.Dispatched || status != "" {
		if machine, err = machine.Dispatch(run.Request.RunID); err != nil {
			t.Fatal(err)
		}
	}
	if status != "" {
		machine = finishReplicaRun(t, machine, run, status, at+1)
	}
	point.Checkpoint = machine.Checkpoint()
	return point, clusterID, owner
}

func finishReplicaRun(t *testing.T, machine checker.Machine, run checker.Run, status contract.Status, at int64) checker.Machine {
	t.Helper()
	machine, _, err := machine.Finish(checker.Completion{RunID: run.Request.RunID, RequestDigest: run.RequestDigest, Result: contract.Result{Schema: 1, Status: status, Reason: "probe"}, At: at, HelperExited: true, ProbesClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	return machine
}

func replicaRuntime(t *testing.T, clusterID, owner [32]byte) *Runtime {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "observations.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &Runtime{Identity: &identity.Identity{Public: owner}, controlPolicy: control.Policy{Cluster: clusterID}, reports: db, checkers: checkerState{observationSizes: map[string]int{}}}
}

func storedRow(t *testing.T, r *Runtime, key string) checkerObservation {
	t.Helper()
	raw, err := r.reports.GetBounded(key, maxCheckerObservationBytes)
	if err != nil {
		t.Fatal(key, err)
	}
	point, err := schema.Decode[checkerObservation](raw)
	if err != nil || point.validate(r.controlPolicy.Cluster, r.Identity.Public) != nil {
		t.Fatal(key, err)
	}
	return point
}

// putShared stores a row the way an sfcd without replica rows did.
func putShared(t *testing.T, r *Runtime, point checkerObservation) {
	t.Helper()
	raw, err := json.Marshal(point)
	if err != nil {
		t.Fatal(err)
	}
	key := checkerObservationKey(point.Checkpoint.Definition)
	if err := r.reports.Write(map[string][]byte{key: raw}); err != nil {
		t.Fatal(err)
	}
	r.checkers.observationSizes[key] = len(key) + len(raw)
}

// The row check of an sfcd that does not know replica rows.
func checkAsBeforeReplicaRows(t *testing.T, r *Runtime) int {
	t.Helper()
	rows, err := r.reports.ScanBounded(checkerObservationPrefix, maxCheckerObservationSlots, maxCheckerObservationTotal)
	if err != nil {
		t.Fatal(err)
	}
	for key, raw := range rows {
		p, err := schema.Decode[checkerObservation](raw)
		if err != nil || p.validate(r.controlPolicy.Cluster, r.Identity.Public) != nil || checkerObservationKey(p.Checkpoint.Definition) != key {
			t.Fatal("an older sfcd would refuse this row", key, err)
		}
	}
	return len(rows)
}

func TestReplicasOnOneServerCountTheirOwnFailures(t *testing.T) {
	failing, clusterID, owner := replicaFixture(t, replicaTaskKey, checker.Prepared, contract.Fail)
	passing, _, _ := replicaFixture(t, otherReplicaTaskKey, checker.Prepared, contract.Pass)
	r := replicaRuntime(t, clusterID, owner)
	for _, point := range []checkerObservation{failing, passing} {
		if err := r.saveCheckerObservation(point); err != nil {
			t.Fatal(err)
		}
	}
	// The next turn of the failing replica reads its own row again.
	key, raw, err := r.checkerRow(failing.Checkpoint.Definition, replicaTaskKey)
	if err != nil {
		t.Fatal(err)
	}
	next, err := schema.Decode[checkerObservation](raw)
	if err != nil {
		t.Fatal(err)
	}
	machine, err := checker.Restore(next.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	machine, run, err := machine.Plan(next.Checkpoint.NextAt)
	if err != nil {
		t.Fatal(err)
	}
	if machine, err = machine.Dispatch(run.Request.RunID); err != nil {
		t.Fatal(err)
	}
	next.Checkpoint = finishReplicaRun(t, machine, run, contract.Fail, next.Checkpoint.NextAt+1).Checkpoint()
	next.row = &checkerRowAt{key: key}
	if err := r.saveCheckerObservation(next); err != nil {
		t.Fatal(err)
	}
	first := storedRow(t, r, checkerRowKey(failing.Checkpoint.Definition, replicaTaskKey))
	second := storedRow(t, r, checkerRowKey(passing.Checkpoint.Definition, otherReplicaTaskKey))
	if first.Checkpoint.Failures != 2 || second.Checkpoint.Failures != 0 || first.Task.Key != replicaTaskKey || second.Task.Key != otherReplicaTaskKey || first.Checkpoint.Definition.Request.Targets[0].TaskKey != replicaTaskKey {
		t.Fatal("replicas share a count", first.Checkpoint.Failures, second.Checkpoint.Failures)
	}
	if n := checkAsBeforeReplicaRows(t, r); n != 0 {
		t.Fatal("replica rows lie where an older sfcd reads", n)
	}
	rows, err := r.checkerRows("tenant/app/service/web/")
	if err != nil || len(rows) != 2 {
		t.Fatal(len(rows), err)
	}
}

func TestReplicaRowUnderTheSharedKeyMovesAtUpgrade(t *testing.T) {
	ctx := context.Background()
	for name, status := range map[string]contract.Status{"with an active run": "", "without an active run": contract.Fail} {
		t.Run(name, func(t *testing.T) {
			point, clusterID, owner := replicaFixture(t, replicaTaskKey, checker.Prepared, status)
			r := replicaRuntime(t, clusterID, owner)
			putShared(t, r, point)
			definition := point.Checkpoint.Definition
			shared, own := checkerObservationKey(definition), checkerRowKey(definition, replicaTaskKey)
			// Until it has moved, its replica reads it and the other does not.
			if key, _, err := r.checkerRow(definition, replicaTaskKey); err != nil || key != shared {
				t.Fatal(key, err)
			}
			if _, _, err := r.checkerRow(definition, otherReplicaTaskKey); !errors.Is(err, storage.ErrMissing) {
				t.Fatal(err)
			}
			var err error
			r.workload, err = workload.OpenManager(filepath.Join(t.TempDir(), "manager.db"), &engine.Client{Owner: engine.Owner(clusterID, owner)}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer r.workload.Close()
			if err = r.recoverCheckerObservations(ctx); err != nil {
				t.Fatal(err)
			}
			moved := storedRow(t, r, own)
			if _, err = r.reports.GetBounded(shared, maxCheckerObservationBytes); !errors.Is(err, storage.ErrMissing) {
				t.Fatal("the shared key is still there", err)
			}
			if moved.Checkpoint.Active != nil || moved.Checkpoint.Sequence != point.Checkpoint.Sequence || status != "" && moved.Checkpoint.Failures != 1 {
				t.Fatal("the row changed on the way", moved.Checkpoint)
			}
			r.checkers.recovered = false
			if err = r.recoverCheckerObservations(ctx); err != nil {
				t.Fatal(err)
			}
			// A shared row written again beside the replica's own row, as after a
			// step back to an older sfcd, is only finished and deleted.
			stale, _, _ := replicaFixture(t, replicaTaskKey, checker.Prepared, "")
			putShared(t, r, stale)
			before := storedRow(t, r, own)
			r.checkers.recovered = false
			if err = r.recoverCheckerObservations(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err = r.reports.GetBounded(shared, maxCheckerObservationBytes); !errors.Is(err, storage.ErrMissing) {
				t.Fatal("the shared key is still there", err)
			}
			if after := storedRow(t, r, own); after.Checkpoint.Sequence != before.Checkpoint.Sequence || after.Checkpoint.Failures != before.Checkpoint.Failures {
				t.Fatal("the old row replaced the replica's own", after.Checkpoint)
			}
		})
	}
}

// app down closes every replica's check, one of them still under the shared key.
func TestClosureRetiresTheChecksOfEveryReplica(t *testing.T) {
	ctx := context.Background()
	own, clusterID, owner := replicaFixture(t, replicaTaskKey, checker.Prepared, "")
	old, _, _ := replicaFixture(t, otherReplicaTaskKey, checker.Prepared, "")
	r := replicaRuntime(t, clusterID, owner)
	if err := r.saveCheckerObservation(own); err != nil {
		t.Fatal(err)
	}
	putShared(t, r, old)
	r.checkers.observationSizes = nil // as after a restart, before recovery
	for _, task := range []deployment.ObjectRef{old.Task, own.Task} {
		if err := r.retireTaskCheckers(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	for _, point := range []checkerObservation{own, old} {
		row := storedRow(t, r, checkerRowKey(point.Checkpoint.Definition, point.Task.Key))
		if row.Checkpoint.Active != nil || !row.Checkpoint.Retire {
			t.Fatal("check not closed", point.Task.Key, row.Checkpoint)
		}
	}
	rows, err := r.checkerRows("")
	if err != nil || len(rows) != 2 {
		t.Fatal(len(rows), err)
	}
	for key := range rows {
		if !strings.HasPrefix(key, checkerReplicaPrefix) {
			t.Fatal("row left under the shared key", key)
		}
	}
}
