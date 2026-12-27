// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// holdResend keeps r from sending cmd again, for a test that looks at the
// person's own resend.
func holdResend(r *Runtime, cmd state.Command) {
	r.commandsAgain.Store(commandAgainKey(cmd), commandAgain{at: time.Now().Add(time.Hour), delay: time.Hour})
}

// A send and the one resend recorded after it never reach the leader, or a
// send reaches it and the answer is lost; also while the app goes down. The
// owner's passes end each with the one result of the stored command.
func verifyRealStepLost(t *testing.T, ctx context.Context, r *Runtime, read func() state.State, userOp func(string, string, uint64, any, ...state.Code) state.Result, mode string) {
	t.Helper()
	apps := func() control.Apps {
		a, e := r.controlPolicy.Apps(read())
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	key := ""
	e, _ := apps().Execution("tenant", "app")
	for _, step := range e.Steps() {
		if step.Kind == "delivery" {
			key = step.Key
		}
	}
	if err := r.advanceCurrentApps(ctx); err != nil {
		t.Fatal("prepare", err)
	}
	e, _ = apps().Execution("tenant", "app")
	s, _ := e.Stage(key)
	if s.Command == nil || !s.Sendable() {
		t.Fatal("delivery step not prepared")
	}
	original := *s.Command
	progress := func(action string) {
		t.Helper()
		for _, row := range apps().Records() {
			if row.App != "app" {
				continue
			}
			if err := r.appProgress(ctx, cluster.View{State: read()}, row, action, key, nil); err != nil {
				t.Fatal(action, err)
			}
		}
	}
	progress("send")
	var applied state.Result
	if mode == "step-answer-lost" {
		raw, _ := state.EncodeCommand(original)
		reply, err := r.appCall(ctx, "app-command", raw)
		if err != nil || reply.Committed == nil || reply.Committed.Result.Code != state.Applied {
			t.Fatal("first send", reply.Committed, err)
		}
		applied = reply.Committed.Result
	}
	if mode != "step-answer-lost" {
		progress("unknown")
		progress("replay")
		progress("send") // recorded, and lost as the first one was
	}
	if mode == "step-lost-down" {
		i, _ := apps().Inventory("tenant", "app")
		userOp("lost-down", "down-app", i.Revision(), control.AppDown{Tenant: "tenant", App: "app", Operation: "stop-lost"})
	}
	for n := 0; n < 8; n++ {
		if err := r.advanceCurrentApps(ctx); err != nil {
			t.Fatal("pass", err)
		}
		if e, ok := apps().Execution("tenant", "app"); ok {
			s, _ = e.Stage(key)
		}
		if s.Result != nil {
			break
		}
	}
	// After a down the command is refused: nothing is made for a stopped app.
	if s.Result == nil || (s.Result.Code == state.Applied) == (mode == "step-lost-down") || *s.Command != original || (s.Replay == nil) != (mode == "step-answer-lost") {
		t.Fatal("the lost command did not end with its result", s.Result, s.Journal.Pending)
	}
	// A refusal leaves nothing in the state.
	if result, found := read().LookupResult(original); mode != "step-lost-down" && (!found || result != *s.Result) || mode == "step-answer-lost" && result != applied {
		t.Fatal("not the one result of the stored command", result, found)
	}
	if s.Journal.Pending != nil && s.Journal.Pending.Phase == reconcile.RecoveryRequired {
		t.Fatal("still unknown")
	}
}

// A command of another ledger epoch is left for a person; one of the kept
// epoch is sent again.
func TestLedgerHoldsOnlyItsEpoch(t *testing.T) {
	var s state.State
	cmd := state.Command{Actor: "user/someone", RequestID: "r", Epoch: s.ModuleEpoch()}
	if !ledgerHolds(s, cmd) {
		t.Fatal("kept request not resent")
	}
	cmd.Epoch++
	if ledgerHolds(s, cmd) {
		t.Fatal("request of another epoch resent")
	}
}
