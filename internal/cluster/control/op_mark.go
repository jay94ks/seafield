// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"

	"github.com/jay94ks/seafield/internal/deployment"
)

// ActionID and OpMark live in internal/deployment, where executions record
// them on the claims of the generations they mint.
type (
	ActionID = deployment.ActionID
	OpMark   = deployment.OpMark
)

// OpID is the ActionID of the request requestID of the account user (the
// account ID, not a display name, so it survives renames).
func OpID(user, requestID string) ActionID {
	h := sha256.New()
	h.Write([]byte("sfc-op-1\x00"))
	h.Write([]byte(user))
	h.Write([]byte{0})
	h.Write([]byte(requestID))
	var id ActionID
	copy(id[:], h.Sum(nil))
	return id
}

// withOp is entry with the pair an intent op writes in this reduction: the
// app book's root revision after the write is Revision+1 (appsBookWrite). It
// is the only writer of an entry's Op (TestOnlyIntentsWriteOp).
func (a Apps) withOp(entry appEntry, op UserOperation) appEntry {
	entry.Op = &OpMark{ID: OpID(op.Session.User, op.RequestID), Revision: a.Revision + 1}
	return entry
}

// setIntent is setEntry for an intent.
func (a Apps) setIntent(key string, entry appEntry, op UserOperation) {
	a.setEntry(key, a.withOp(entry, op))
}

// OpOf is the current action pair of an app, or false before any intent
// wrote one. The mark is a copy.
func (a Apps) OpOf(tenant, app string) (OpMark, bool) {
	e, ok := a.lookup(appKey(tenant, app))
	if !ok || e.Op == nil {
		return OpMark{}, false
	}
	return *e.Op, true
}

// TaskOp is the action that minted the current generation of the step key of
// an app (a task's resource key), with that generation as the revision it
// made. It is false before the app has a claim for the key, or for a claim
// written before claims carried an action. It does not change when a later
// intent only touches another service or app state: only a new generation of
// this step (never a Noop) replaces it.
func (a Apps) TaskOp(tenant, app, key string) (OpMark, bool) {
	e, ok := a.lookup(appKey(tenant, app))
	if !ok {
		return OpMark{}, false
	}
	for _, c := range e.Inventory.Claims() {
		if c.Step.Key == key && !c.Removed && c.Action != nil {
			return OpMark{ID: *c.Action, Revision: c.Result.Generation}, true
		}
	}
	return OpMark{}, false
}
