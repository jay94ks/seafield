// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"sync"

	"github.com/jay94ks/seafield/internal/deployment"
)

// appEntryViews holds read-only views derived from an entry's immutable
// Inventory, made at most once. Inventory.Claims and Execution.Blueprint
// copy through JSON on every call; validation and projection call them for
// every app on every Raft apply, though an unchanged row (appRowsChecked)
// keeps the same entry and so the same views
// (devel/design/incremental-validation.md 3.3). Only decodeApps sets it;
// an entry without one (an owned copy, a reducer's new entry) computes
// fresh each time.
type appEntryViews struct {
	// key is the Inventory the views were made from. An entry copied by
	// value and given another Inventory keeps the pointer, so each read
	// checks it and computes fresh when it differs.
	key deployment.ViewKey

	claimsOnce sync.Once
	claims     []deployment.Claim

	planOnce sync.Once
	plan     deployment.Blueprint
	planOK   bool
}

// readClaims is entry.Inventory.Claims() for reading only: the slice and
// what it points to may be shared and must not be changed.
func (e appEntry) readClaims() []deployment.Claim {
	if e.views == nil || e.views.key != e.Inventory.ViewKey() {
		return e.Inventory.Claims()
	}
	e.views.claimsOnce.Do(func() { e.views.claims = e.Inventory.Claims() })
	return e.views.claims
}

// readPlan is the active execution's Blueprint for reading only (never call
// a method that changes it), and whether an execution is active.
func (e appEntry) readPlan() (deployment.Blueprint, bool) {
	if e.views == nil || e.views.key != e.Inventory.ViewKey() {
		execution, ok := e.Inventory.Execution()
		if !ok {
			return deployment.Blueprint{}, false
		}
		return execution.Blueprint(), true
	}
	e.views.planOnce.Do(func() {
		if execution, ok := e.Inventory.Execution(); ok {
			e.views.plan, e.views.planOK = execution.Blueprint(), true
		}
	})
	return e.views.plan, e.views.planOK
}

// ownClaim deep-copies one shared claim for a caller that keeps it.
func ownClaim(c deployment.Claim) deployment.Claim {
	raw, err := json.Marshal(c)
	var out deployment.Claim
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return c
	}
	return out
}
