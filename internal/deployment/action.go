// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// ActionID names one action (an intent a user submitted) on a record: the
// first 16 bytes of SHA-256 over the actor and the request ID. The submitting
// node knows both before the entry is applied, so the node that executes the
// action can file its live receipt under the same ID
// (internal/live.Receipts); the ID is never an index into Raft state.
type ActionID [16]byte

func (id ActionID) String() string { return hex.EncodeToString(id[:]) }

func (id ActionID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

func (id *ActionID) UnmarshalText(b []byte) error {
	if len(b) != 2*len(id) {
		return errors.New("control: an action ID is 32 hex digits")
	}
	_, err := hex.Decode(id[:], b)
	return err
}

// OpMark is the current action on a record and the root revision that action
// wrote (devel receipt-ledger.md section 2). One pair per record: the next
// intent overwrites it, and nothing else touches it, so a report or progress
// change keeps naming the action that made the revision. A live receipt of
// that ID counts as proof the action ran only when its revision is this one
// (internal/live.Receipts.Verify). Nothing reads it yet.
type OpMark struct {
	ID       ActionID
	Revision uint64
}

// systemAction is the ActionID of an execution no user intent began (a node
// drain, an automatic sync): derived once, where the execution is created,
// from the identity that submitted it and its operation ID. Every generation
// an execution mints names an action this way (devel receipt-ledger.md).
func systemAction(submitter, operation string) ActionID {
	h := sha256.New()
	h.Write([]byte("sfc-op-sys-1\x00"))
	h.Write([]byte(submitter))
	h.Write([]byte{0})
	h.Write([]byte(operation))
	var id ActionID
	copy(id[:], h.Sum(nil))
	return id
}

// actionOf is the pointer form a selection stores; nil when ctx has no user
// action (the execution then derives its own).
func actionOf(ctx PlanningContext) *ActionID {
	if ctx.Action == (ActionID{}) {
		return nil
	}
	a := ctx.Action
	return &a
}

// withAction is ctx carrying a stored action, for a begin that continues an
// earlier selection.
func (ctx PlanningContext) withAction(a *ActionID) PlanningContext {
	if a != nil {
		ctx.Action = *a
	}
	return ctx
}

// Action is the action that began the execution. It is false for an
// execution written before executions carried one.
func (e Execution) Action() (ActionID, bool) {
	if e.d.Action == nil {
		return ActionID{}, false
	}
	return *e.d.Action, true
}
