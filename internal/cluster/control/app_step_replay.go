// SPDX-License-Identifier: Apache-2.0

package control

import "github.com/jay94ks/seafield/internal/cluster/state"

// AppStepReplay names one deploy stage whose command send was left Unknown
// and lets its owner send that exact command once more. It changes no plan,
// target or native effect; the shared ledger deduplicates the command.
type AppStepReplay struct {
	Tenant, App, Operation, Key string
	Command                     [32]byte
}

func (p Policy) reduceAppStepReplay(s state.State, a Apps, op UserOperation, settles bool) (map[string][]byte, state.Code) {
	var q AppStepReplay
	if canonical(op.Change.Payload, &q) != nil || q.Tenant == "" || q.App == "" || q.Operation == "" || q.Key == "" || q.Command == ([32]byte{}) {
		return nil, state.Invalid
	}
	entry, found := a.entries[appKey(q.Tenant, q.App)]
	if !found {
		return state.Refuse("no app of that name")
	}
	if entry.Inventory.Revision() != op.Change.Expected {
		return nil, state.ConditionFailed
	}
	if retirement, retiring := entry.Inventory.Retirement(); retiring && !(settles && retirement.Down) {
		return state.Refuse("the app is retiring")
	}
	e, ok := entry.Inventory.Execution()
	if !ok || e.ActiveOperation() != q.Operation {
		return state.Refuse("the replay is for another operation than the app's active one")
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	if p.authorizeAppStep(s, c, entry, e, q.Key) != nil {
		return nil, state.Forbidden
	}
	authorize := e.AuthorizeReplay
	if settles {
		authorize = e.AuthorizeSettlingReplay
	}
	e, err = authorize(e.Revision(), q.Key, op.RequestID, q.Command, s)
	if err != nil {
		return appRefusal("the replay is not authorized", err)
	}
	if entry.Inventory, err = p.advanceAppInventory(s, entry.Inventory, e); err != nil {
		return appRefusal("the inventory cannot advance", err)
	}
	a.entries[appKey(q.Tenant, q.App)] = entry
	return p.appsCheckpoint(s, a, uint64(op.At))
}
