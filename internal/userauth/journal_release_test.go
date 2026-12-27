// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestFullJournalDropsOnlySettledRecordsOfOlderEpochs(t *testing.T) {
	home, c, s, _ := journalFixture(t)
	for i := 0; i < operationLimit; i++ {
		op := journalOperation(t, c, s, fmt.Sprintf("old-%d", i))
		if _, err := StageOperation(home, c, op); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			if err := RecordOperationResult(home, c, s, op, state.Result{Code: state.Applied, Index: 10}); err != nil {
				t.Fatal(err)
			}
		}
	}
	var notes []string
	c.JournalNotice = func(l string) { notes = append(notes, l) }
	next := journalOperation(t, c, s, "epoch2")
	next.Epoch = 2
	next.Signature = ed25519.Sign(c.Self.Private, control.OperationBytes(next))
	if _, err := StageOperation(home, c, next); err != nil {
		t.Fatal("a full journal of older epochs was not cleared", err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "dropped 128 settled") {
		t.Fatal("the drop is not said once", notes)
	}
	if _, err := LoadOperation(home, c, s, "old-0"); !errors.Is(err, ErrOperationMissing) {
		t.Fatal("settled old record kept", err)
	}
	if _, err := LoadOperation(home, c, s, "old-1"); err != nil {
		t.Fatal("an unsettled record was dropped", err)
	}
}

func TestSameEpochFullJournalNamesWhatItHolds(t *testing.T) {
	home, c, s, _ := journalFixture(t)
	for i := 0; i < operationLimit; i++ {
		op := journalOperation(t, c, s, fmt.Sprintf("op-%d", i))
		if _, err := StageOperation(home, c, op); err != nil {
			t.Fatal(err)
		}
		if i < 10 {
			if err := RecordOperationResult(home, c, s, op, state.Result{Code: state.Applied, Index: 10}); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, err := StageOperation(home, c, journalOperation(t, c, s, "over"))
	if !errors.Is(err, ErrOperationJournalFull) || !strings.Contains(err.Error(), "10 settled in this epoch, 246 not settled") {
		t.Fatal("the full journal does not say what it holds", err)
	}
}

func TestReleaseListsOnlySettledOldestFirstAndDropsAfterApplied(t *testing.T) {
	home, c, s, _ := journalFixture(t)
	if got := ReleasableOperations(home, c, s, 1); len(got) != 0 {
		t.Fatal("an empty journal released", got)
	}
	for i := 0; i < releaseThreshold+10; i++ {
		op := journalOperation(t, c, s, fmt.Sprintf("op-%03d", i))
		op.At = s.IssuedAt + int64(i)
		op.Signature = ed25519.Sign(c.Self.Private, control.OperationBytes(op))
		if _, err := StageOperation(home, c, op); err != nil {
			t.Fatal(err)
		}
		if i%3 != 0 {
			if err := RecordOperationResult(home, c, s, op, state.Result{Code: state.Applied, Index: 10}); err != nil {
				t.Fatal(err)
			}
		}
	}
	ids := ReleasableOperations(home, c, s, 1)
	if len(ids) != state.MaxRelease || ids[0] != "op-001" || ids[1] != "op-002" || ids[2] != "op-004" {
		t.Fatal("not the oldest settled ones", ids)
	}
	if got := ReleasableOperations(home, c, s, 2); len(got) != 0 {
		t.Fatal("released across epochs", got)
	}
	carrier := journalOperation(t, c, s, "carrier")
	carrier.Release = ids
	carrier.Signature = ed25519.Sign(c.Self.Private, control.OperationBytes(carrier))
	if _, err := StageOperation(home, c, carrier); err != nil {
		t.Fatal(err)
	}
	// Refused by the cluster: nothing is dropped here.
	if err := RecordOperationResult(home, c, s, carrier, state.Result{Code: state.ConditionFailed, Index: 11}); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOperation(home, c, s, "op-001"); err != nil {
		t.Fatal("dropped on an operation the cluster did not apply", err)
	}
	carrier2 := journalOperation(t, c, s, "carrier2")
	carrier2.Release = ids
	carrier2.Signature = ed25519.Sign(c.Self.Private, control.OperationBytes(carrier2))
	if _, err := StageOperation(home, c, carrier2); err != nil {
		t.Fatal(err)
	}
	if err := RecordOperationResult(home, c, s, carrier2, state.Result{Code: state.Applied, Index: 12}); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOperation(home, c, s, "op-001"); !errors.Is(err, ErrOperationMissing) {
		t.Fatal("a released record stayed", err)
	}
	if _, err := LoadOperation(home, c, s, "op-000"); err != nil {
		t.Fatal("an unsettled record was dropped", err)
	}
}

func TestFullJournalTakesTheReleasingOperation(t *testing.T) {
	home, c, s, _ := journalFixture(t)
	for i := 0; i < operationLimit; i++ {
		op := journalOperation(t, c, s, fmt.Sprintf("op-%d", i))
		if _, err := StageOperation(home, c, op); err != nil {
			t.Fatal(err)
		}
		if err := RecordOperationResult(home, c, s, op, state.Result{Code: state.Applied, Index: 10}); err != nil {
			t.Fatal(err)
		}
	}
	ids := ReleasableOperations(home, c, s, 1)
	if len(ids) != state.MaxRelease {
		t.Fatal("nothing to release from a full journal", ids)
	}
	carrier := journalOperation(t, c, s, "carrier")
	carrier.Release = ids
	carrier.Signature = ed25519.Sign(c.Self.Private, control.OperationBytes(carrier))
	if _, err := StageOperation(home, c, carrier); err != nil {
		t.Fatal("the releasing operation had no slot", err)
	}
	if err := RecordOperationResult(home, c, s, carrier, state.Result{Code: state.Applied, Index: 12}); err != nil {
		t.Fatal(err)
	}
	if _, err := StageOperation(home, c, journalOperation(t, c, s, "next")); err != nil {
		t.Fatal("the next operation still has no slot", err)
	}
}

// An operation that carried a release is released like any other once it is
// settled: a long run of operations never fills the journal.
func TestLongRunNeverFillsTheJournal(t *testing.T) {
	home, c, s, _ := journalFixture(t)
	for i := 0; i < 3000; i++ {
		op := journalOperation(t, c, s, fmt.Sprintf("op-%05d", i))
		op.At = s.IssuedAt + int64(i)
		op.Release = ReleasableOperations(home, c, s, 1)
		op.Signature = ed25519.Sign(c.Self.Private, control.OperationBytes(op))
		if _, err := StageOperation(home, c, op); err != nil {
			t.Fatalf("operation %d has no slot: %v", i, err)
		}
		if err := RecordOperationResult(home, c, s, op, state.Result{Code: state.Applied, Index: uint64(10 + i)}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := operationRoot(home, c, s.User, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	settled, unsettled := journalCounts(r, c, s, 1)
	if settled+unsettled >= operationLimit || unsettled != 0 {
		t.Fatalf("journal holds %d settled, %d unsettled after 3000 operations", settled, unsettled)
	}
	// The journal holds about the newest 192; without the fix about one record
	// in 32 (the ones that carried a release) stays for good, old ones too.
	records, err := journalRecords(r, c, s)
	if err != nil {
		t.Fatal(err)
	}
	old := 0
	for _, rec := range records {
		if rec.Operation.RequestID < "op-02600" {
			old++
		}
	}
	if old != 0 {
		t.Fatalf("%d records older than the newest 400 operations are still in the journal", old)
	}
}

// Incident #1943 follow-up: a refused journal operation names the check that
// refused it, and still matches ErrPrivateState.
func TestJournalRefusalNamesTheCheck(t *testing.T) {
	home, c, s, _ := journalFixture(t)
	op := journalOperation(t, c, s, "same-id")
	if _, err := StageOperation(home, c, op); err != nil {
		t.Fatal(err)
	}
	other := journalOperation(t, c, s, "same-id")
	other.RootRevision = 9
	other.Signature = ed25519.Sign(c.Self.Private, control.OperationBytes(other))
	_, err := StageOperation(home, c, other)
	if !errors.Is(err, ErrPrivateState) || !strings.Contains(err.Error(), "request ID already holds a different operation") {
		t.Fatal("the refusal does not say which check failed", err)
	}
}
