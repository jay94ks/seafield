// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

func TestOpIDIsStable(t *testing.T) {
	a := OpID("user-1", "req-1")
	if a != OpID("user-1", "req-1") || a == OpID("user-2", "req-1") || a == OpID("user-1", "req-2") || a == OpID("user-1req", "-1") {
		t.Fatal("OpID must be a function of exactly (user, request)")
	}
	b, err := json.Marshal(OpMark{ID: a, Revision: 7})
	var back OpMark
	if err != nil || json.Unmarshal(b, &back) != nil || back != (OpMark{ID: a, Revision: 7}) {
		t.Fatal("OpMark round trip", string(b), err)
	}
	if json.Unmarshal([]byte(`{"ID":"zz","Revision":1}`), &back) == nil {
		t.Fatal("a malformed action ID was accepted")
	}
}

// An intent writes the pair (the action and the root revision it made); the
// reports that follow change the record but never the pair; a new intent
// overwrites it; a snapshot round trip keeps it.
func TestIntentWritesTheOpPairAndReportsKeepIt(t *testing.T) {
	f, original := downCASFixture(t)
	key := appKey("tenant", "first")
	a, _ := f.p.Apps(f.s)
	if a.entry(key).Op != nil {
		t.Fatal("an app that no intent touched carries a pair")
	}
	root := f.s.Object(AppsKey).Revision
	payload := AppDown{Tenant: "tenant", App: "first", Operation: "original-down", Target: original.DownTarget}
	op, command := signedDownCAS(t, f, "original-down", original.Revision, root, payload, true)
	applyDownCAS(t, f, command, state.Applied)

	a, _ = f.p.Apps(f.s)
	want := OpMark{ID: OpID(op.Session.User, "original-down"), Revision: a.Revision}
	if got := a.entry(key).Op; got == nil || *got != want {
		t.Fatalf("pair after the intent: %v, want %v", got, want)
	}
	if got, ok := a.OpOf("tenant", "first"); !ok || got != want {
		t.Fatal("OpOf", got, ok)
	}
	if _, ok := a.OpOf("tenant", "ghost"); ok {
		t.Fatal("OpOf of an unknown app")
	}

	// A progress report changes the record and moves the root; the pair stays.
	advanceDownCASObservation(t, f)
	later, _ := f.p.Apps(f.s)
	if later.Revision <= a.Revision {
		t.Fatal("the report did not move the root revision")
	}
	if got := later.entry(key).Op; got == nil || *got != want {
		t.Fatalf("a report changed the pair: %v, want %v", got, want)
	}

	// The pair survives a snapshot round trip and a row decode.
	encoded, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.s, err = state.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	restored, _ := f.p.Apps(f.s)
	if got := restored.entry(key).Op; got == nil || *got != want {
		t.Fatalf("the snapshot lost the pair: %v", got)
	}

	// The next intent overwrites it: one pair per record, never a list.
	next := restored.withOp(appEntry{}, op).Op
	if next.Revision != restored.Revision+1 || *next != (OpMark{ID: want.ID, Revision: restored.Revision + 1}) {
		t.Fatal("the pair of a later intent", next)
	}
	e := restored.entry(key)
	restored.setIntent(key, e, UserOperation{Session: op.Session, RequestID: "second"})
	if got := restored.entry(key).Op; got == nil || got.ID != OpID(op.Session.User, "second") || got.Revision != restored.Revision+1 {
		t.Fatalf("the next intent did not overwrite the pair: %v", got)
	}
}

// Only the helper in op_mark.go assigns an entry's Op: a report or progress
// reduction cannot move the pair by writing it (rows copy it as a struct
// field, which is not an assignment).
func TestOnlyIntentsWriteOp(t *testing.T) {
	assign := regexp.MustCompile(`\.Op\s*(=|\+\+|--)[^=]`)
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("no sources", err)
	}
	for _, f := range files {
		if f == "op_mark.go" || strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if assign.MatchString(line) && !strings.HasPrefix(strings.TrimSpace(line), "//") {
				t.Fatalf("%s:%d assigns an Op outside op_mark.go: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// The execution a deploy intent begins names the intent's action, copied from
// the same OpID the app row's pair uses, and the generation a step minted is
// read with that action (TaskOp). Another intent that mints no generation
// leaves the step's pair alone.
func TestTaskOpIsTheActionThatMintedTheGeneration(t *testing.T) {
	f, q, revision := beginCASFixture(t)
	web := deployment.ResourceKey("task", "tenant", "first", "web")
	apps, _ := f.p.Apps(f.s)
	// The fixture began its first deployment outside the reducer, so its claims
	// carry the action derived for an execution no intent began: present, and
	// not any user's.
	first, ok := apps.TaskOp("tenant", "first", web)
	if !ok || first.ID == (ActionID{}) || first.Revision == 0 {
		t.Fatalf("TaskOp of a minted generation: %v %v", first, ok)
	}
	if _, ok := apps.TaskOp("tenant", "first", web+"-ghost"); ok {
		t.Fatal("TaskOp of an unknown step")
	}
	if _, ok := apps.TaskOp("tenant", "ghost", web); ok {
		t.Fatal("TaskOp of an unknown app")
	}

	// A real begin-app intent: its execution carries the intent's action.
	root := f.s.Object(AppsKey).Revision
	op, command := signedBeginCAS(t, f, "accept-replacement", revision, root, q)
	applyDownCAS(t, f, command, state.Applied)
	after, _ := f.p.Apps(f.s)
	e, ok := after.Execution("tenant", "first")
	want := OpID(op.Session.User, "accept-replacement")
	if got, has := e.Action(); !ok || !has || got != want {
		t.Fatalf("the execution's action %v, want the intent's %v", got, want)
	}
	if pair, has := after.OpOf("tenant", "first"); !has || pair.ID != want {
		t.Fatal("the app row's pair and the execution's action are not the same ID")
	}
	// Nothing minted a new generation yet, so the step's pair is the first one.
	if again, ok := after.TaskOp("tenant", "first", web); !ok || again != first {
		t.Fatalf("an intent that minted no generation changed the task pair: %v, was %v", again, first)
	}
}

// A manual CD sync (the replan path) begins an execution that carries that
// sync intent's action: the same OpID the app row's pair holds.
func TestManualSyncExecutionCarriesTheSyncIntentsAction(t *testing.T) {
	f := syncCASFixture(t)
	publishSyncCASSource(t, f, "first-read", syncCASBody(t, f))
	q, revision := syncCASSelection(t, f)
	root := f.s.Object(AppsKey).Revision
	op, cmd := signedSyncCAS(t, f, "target-sync", "sync-app", root, revision, q)
	applyDownCAS(t, f, cmd, state.Applied)
	a, _ := f.p.Apps(f.s)
	want := OpID(op.Session.User, "target-sync")
	e, active := a.Execution("tenant", "source-app")
	if got, has := e.Action(); !active || !has || got != want {
		t.Fatalf("the sync's execution carries %v, want the intent's %v", got, want)
	}
	if pair, has := a.OpOf("tenant", "source-app"); !has || pair.ID != want {
		t.Fatal("the app row's pair and the execution's action are not the same ID")
	}
}
