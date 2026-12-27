// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/workload"
)

func TestTaskPreparationFailureEndsTheDeployment(t *testing.T) {
	if PreparationFailure(fmt.Errorf("resolve: %w", workload.ErrProcessUser)) != FailureProcessUser || PreparationFailure(workload.ErrProcess) != FailureProcessInvalid || PreparationFailure(errors.New("UNAVAILABLE")) != "" || PreparationFailure(nil) != "" {
		t.Fatal("permanent preparation errors are not named")
	}
	x := runFixture(t)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	x.before(db)
	x.prepare(db)
	cmd := x.send(db)
	x.save(x.e.Commit(x.e.Revision(), db, cmd, x.apply(cmd)))
	if x.e.Status() != "Verifying" && x.e.Status() != "Applying" {
		t.Fatal("fixture status", x.e.Status())
	}
	failure := func(change func(*Observation)) Observation {
		o := x.observation(db, false, false)
		o.Native, o.Applied, o.Failure = NeverObservedNative, false, FailureProcessUser
		change(&o)
		return signCompletion(x, o)
	}
	for _, change := range []func(*Observation){
		func(o *Observation) { o.Failure = "SOMETHING" },
		func(o *Observation) { o.Native = "container" },
		func(o *Observation) { o.Applied = true },
		func(o *Observation) { o.StartedAt = 1 },
	} {
		if _, err := x.e.Observe(x.e.Revision(), failure(change), x.now); err == nil {
			t.Fatal("a malformed failure fact was accepted")
		}
	}
	x.save(x.e.Observe(x.e.Revision(), failure(func(*Observation) {}), x.now))
	if x.e.Status() != "Failed" || !summarize(x.e, x.e.Status()).Failed {
		t.Fatal("a failed Task left the deployment", x.e.Status())
	}
	if got := x.e.Failures(8); len(got) != 1 || !strings.Contains(got[0], db) || !strings.Contains(got[0], "non-zero UID:GID") {
		t.Fatal("failure text", got)
	}
	if _, r := x.e.HealthWithReason(x.now); r == nil || r.Code != HealthTaskFailed || r.Key != db || r.Failure != FailureProcessUser {
		t.Fatalf("failed reason = %+v", r)
	}
	// The failure is final: it cannot turn into a running container.
	if _, err := x.e.Observe(x.e.Revision(), signCompletion(x, x.observation(db, true, false)), x.now); err == nil {
		t.Fatal("a failed Task became running")
	}
	if _, err := x.e.Finish(x.e.Revision(), x.now); err == nil {
		t.Fatal("a failed deployment finished")
	}
	// Stop still closes it: the owner reports the never-created container gone.
	x.save(x.e.stop(x.e.Revision(), true))
	released := x.observation(db, false, true)
	released.Native = NeverObservedNative
	x.save(x.e.Observe(x.e.Revision(), signCompletion(x, released), x.now))
}

// "Fix it and deploy again": a new deploy replaces a Failed execution once
// nothing of it is still being sent, retires the Task that never started
// and runs to Succeeded. While a send is open it still waits.
func TestNewDeployReplacesASettledFailedDeployment(t *testing.T) {
	x := newInventoryFixture(t)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	x.before(db)
	x.prepare(db)
	cmd := x.send(db)
	x.save(x.e.Commit(x.e.Revision(), db, cmd, x.apply(cmd)))
	o := x.observation(db, false, false)
	o.Native, o.Applied, o.Failure = NeverObservedNative, false, FailureProcessUser
	x.save(x.e.Observe(x.e.Revision(), signCompletion(x.executionFixture, o), x.now))
	x.sync()
	if x.e.Status() != "Failed" || !x.e.settledFailure() {
		t.Fatal("fixture status", x.e.Status())
	}
	// A later step whose send is still open keeps the original pending.
	web := ResourceKey("task", "tenant", "php-mysql", "web")
	for _, s := range x.b.Steps() {
		if st, _ := x.e.Stage(s.Key); st.Command == nil && s.Key != web {
			if open, _, err := x.e.Prepare(x.f.c, x.e.Revision(), s.Key, x.shared.Object(s.Key), x.now); err == nil {
				if open.settledFailure() {
					t.Fatal("a prepared send counted as settled", s.Key)
				}
				break
			}
		}
	}
	b, ctx := x.current(smallCompose(t))
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "retry", "submitter", 1, false))
	x.b = b
	x.e, _ = x.a.Execution()
	if x.e.d.Operation != "retry" || len(x.a.d.History) != 1 || x.a.d.History[0].ID != "operation" || !x.a.d.History[0].Failed {
		t.Fatal("the failed deploy was not kept in history", x.a.d.History)
	}
	closeReplacementWave(t, x)
	applyReplacementWave(t, x)
	for _, s := range x.b.Steps() {
		if st, _ := x.e.Stage(s.Key); st.Command == nil {
			x.completeStep(s.Key)
			x.sync()
		}
	}
	if _, ok := x.a.Retirement(); !ok {
		x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
		x.e, _ = x.a.Execution()
	}
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" || x.e.ActiveOperation() != "retry" {
		t.Fatal("the redeploy did not finish", x.e.Status())
	}
}

// A container that started and then exited non-zero is final: after "fix it
// and deploy again" the new deploy replaces it once nothing of it is still
// being sent, with no `app down` first. The proof is the signed exit fact (an
// expired report holding it is the same fact). A redeploy with nothing changed
// (the cause was fixed outside) and one with a changed service both work, the
// crashed run stays in history as failed and every claim of it is kept.
func TestNewDeployReplacesACrashedDeploymentOnceNothingIsBeingSent(t *testing.T) {
	crashedFixture := func(t *testing.T, expire bool) *inventoryFixture {
		x := newInventoryFixture(t)
		db := ResourceKey("task", "tenant", "php-mysql", "db")
		x.before(db)
		x.completeStep(db)
		x.completeStep(ResourceKey("inputs", "tenant", "php-mysql", "db"))
		if x.e.crashed() {
			t.Fatal("a running deployment counts as crashed")
		}
		o := x.observation(db, false, false)
		o.Exit = &engine.ContainerExit{Code: 1, StartedAt: 50_000_000_001, FinishedAt: 99_999_999_999}
		x.save(x.e.Observe(x.e.Revision(), signCompletion(x.executionFixture, o), x.now))
		if expire {
			i := x.e.index(db)
			x.save(x.e.ExpireObservation(x.e.Revision(), db, x.e.d.Stages[i].Observation.Sequence, x.now+1_000_000, 10))
		}
		x.sync()
		if !x.e.crashed() || x.e.Status() == "Failed" || !x.e.settledFailure() {
			t.Fatal("a crashed, settled deployment is not replaceable", expire)
		}
		return x
	}
	for _, expire := range []bool{false, true} {
		for _, changed := range []bool{false, true} {
			x := crashedFixture(t, expire)
			before := map[string]bool{}
			for _, c := range x.a.Claims() {
				before[c.Step.Key] = true
			}
			compose := smallCompose(t)
			if changed {
				web := compose.Services["web"]
				web.Environment = Environment{"FIXED": "1"}
				compose.Services["web"] = web
			}
			b, ctx := x.current(compose)
			x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "retry", "submitter", 1, false))
			x.e, _ = x.a.Execution()
			if x.e.d.Operation != "retry" || len(x.a.d.History) != 1 || !x.a.d.History[0].Failed {
				t.Fatal("the crashed deploy was not kept in history as failed", x.a.d.History)
			}
			after := map[string]bool{}
			for _, c := range x.a.Claims() {
				after[c.Step.Key] = true
			}
			for k := range before {
				if !after[k] {
					t.Fatal("a claim of the crashed deploy was dropped", k, expire, changed)
				}
			}
		}
	}
}

// Anything of the crashed operation that is still being sent keeps the original
// pending, so nothing runs twice: a step prepared next to the crash, a Command
// with no Result, and an authorized replay each refuse the new deploy.
func TestCrashedDeploymentWithASendStillOpenStaysPending(t *testing.T) {
	base := func(t *testing.T) *inventoryFixture {
		x := newInventoryFixture(t)
		db := ResourceKey("task", "tenant", "php-mysql", "db")
		x.before(db)
		x.completeStep(db)
		x.completeStep(ResourceKey("inputs", "tenant", "php-mysql", "db"))
		o := x.observation(db, false, false)
		o.Exit = &engine.ContainerExit{Code: 1, StartedAt: 50_000_000_001, FinishedAt: 99_999_999_999}
		x.save(x.e.Observe(x.e.Revision(), signCompletion(x.executionFixture, o), x.now))
		x.sync()
		if !x.e.settledFailure() {
			t.Fatal("fixture is not settled")
		}
		return x
	}
	web := ResourceKey("task", "tenant", "php-mysql", "web") // the second node's stage
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	// Every other step of this plan waits on the crashed one, so a send that is
	// open next to the crash cannot be produced by Prepare here: it is written
	// into the stored stage, and each shape refuses the new deploy.
	for name, edit := range map[string]func(*StageRecord){
		"a Command with no Result": func(s *StageRecord) { s.Command, s.Result = &state.Command{Key: "k"}, nil },
		"an authorized replay":     func(s *StageRecord) { s.Replay = &MutationReplay{Request: "again", Revision: 1} },
		"a pending journal entry":  func(s *StageRecord) { s.Journal.Pending = &reconcile.Operation{Phase: reconcile.Prepared} },
	} {
		for _, key := range []string{db, web} {
			x := base(t)
			open, err := x.e.cloneAt(x.e.d.Revision)
			if err != nil {
				t.Fatal(err)
			}
			i := open.index(key)
			if key == web && open.d.Stages[i].Command != nil {
				t.Fatal("the second node's stage already has a command")
			}
			edit(&open.d.Stages[i])
			if open.settledFailure() {
				t.Fatalf("%s on %s counted as settled next to a crash", name, key)
			}
			if !open.crashed() {
				t.Fatal("the crash fact was lost")
			}
		}
	}
}

// A clean exit is not a crash, and a restart that supersedes the exit makes
// the stage not crashed again (the exit is final only until a recorded restart).
func TestOnlyANonZeroRecordedExitIsACrash(t *testing.T) {
	x := newInventoryFixture(t)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	x.before(db)
	x.completeStep(db)
	x.completeStep(ResourceKey("inputs", "tenant", "php-mysql", "db"))
	o := x.observation(db, false, false)
	o.Exit = &engine.ContainerExit{Code: 0, StartedAt: 50_000_000_001, FinishedAt: 99_999_999_999}
	x.save(x.e.Observe(x.e.Revision(), signCompletion(x.executionFixture, o), x.now))
	if x.e.crashed() {
		t.Fatal("exit 0 counted as a crash")
	}
}

// Once a recorded restart replaces the exit with a running container (the only
// way the exit changes), the stage is no longer crashed and the deploy waits
// again; this reads the stored observation only, not a report's age.
func TestARestartedContainerIsNoLongerACrash(t *testing.T) {
	x := newInventoryFixture(t)
	db := ResourceKey("task", "tenant", "php-mysql", "db")
	x.before(db)
	x.completeStep(db)
	x.completeStep(ResourceKey("inputs", "tenant", "php-mysql", "db"))
	o := x.observation(db, false, false)
	o.Exit = &engine.ContainerExit{Code: 2, StartedAt: 50_000_000_001, FinishedAt: 99_999_999_999}
	x.save(x.e.Observe(x.e.Revision(), signCompletion(x.executionFixture, o), x.now))
	if !x.e.crashed() {
		t.Fatal("a recorded exit 2 is not a crash")
	}
	running, err := x.e.cloneAt(x.e.d.Revision)
	if err != nil {
		t.Fatal(err)
	}
	r := *running.d.Stages[running.index(db)].Observation
	r.Exit = nil
	running.d.Stages[running.index(db)].Observation = &r
	if running.crashed() || running.settledFailure() {
		t.Fatal("a running container counts as crashed")
	}
}
