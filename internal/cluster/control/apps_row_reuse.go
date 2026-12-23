// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"testing"
)

// appRowReuseVerify makes every reused row be compared with a full encode and
// panics on a difference. It is on in every test binary and under
// SFC_VALIDATE=shadow, so each reducer test also checks the reuse.
// appRowReuse turns the reuse off for the old-versus-new byte comparison test.
var appRowReuse = true

var appRowReuseVerify = testing.Testing() || validateMode() == validateShadow

// Every app command used to re-encode every app's row (FollowInventory,
// Inventory/Delivery Marshal and validation), so a commit cost grew with the
// whole book. A row is a pure function of the app's entry, the previous
// committed entry of that app (captureCDHistory) and the signing time. The
// committed bytes must stay identical, so a row is reused only when that app
// is provably the one the previous committed book already holds:
//
//   - the metadata fields of the entry (everything but Inventory and Delivery:
//     Standalone, Local, LocalEdit, CDHistory, CDDecision, TaskRestarts,
//     Versions, Origin, Down, Compacted, DeliveryInput, Sync, PendingSync and
//     the counters) marshal to the same bytes as the previous entry's. A
//     write through a pointer or slice field shows up here.
//   - Inventory.Revision and Delivery.Revision equal the previous entry's.
//     Inventory and Delivery are immutable values whose every transition
//     returns a new value with a bumped Revision, and ViewKey (the identity of
//     its claims and execution records) is the same.
//
// Global inputs of a row: the cluster (fixed) and `at`, which captureCDHistory
// only reads when it adds a history record; an unchanged entry already holds
// every record it would add, so `at` does not change a reused row.

// reusableRow is the previous committed row of key when entry is unchanged.
func (a Apps) reusableRow(key string, entry appEntry) (appRow, bool) {
	row, ok := a.diskRows[key]
	if !ok || !appRowReuse {
		return appRow{}, false
	}
	prior, ok := a.lookup(key)
	if !ok || prior.Inventory.Revision() != entry.Inventory.Revision() || prior.Inventory.ViewKey() != entry.Inventory.ViewKey() || (prior.Delivery == nil) != (entry.Delivery == nil) {
		return appRow{}, false
	}
	if entry.Delivery != nil && prior.Delivery.Revision() != entry.Delivery.Revision() {
		return appRow{}, false
	}
	if !bytes.Equal(appEntryMetadata(prior), appEntryMetadata(entry)) {
		return appRow{}, false
	}
	return row, true
}

func appEntryMetadata(e appEntry) []byte {
	raw, err := json.Marshal(appRow{Standalone: e.Standalone, LocalEdit: e.LocalEdit, Local: e.Local, CDHistory: e.CDHistory, CDHistoryNext: e.CDHistoryNext, CDDecision: e.CDDecision, TaskRestarts: e.TaskRestarts, LastVersion: e.LastVersion, Versions: e.Versions, Origin: e.Origin, Down: e.Down, Op: e.Op, Compacted: e.Compacted, Adopted: e.Adopted, DeliveryInput: e.DeliveryInput, Sync: e.Sync, PendingSync: e.PendingSync})
	if err != nil {
		return nil
	}
	return raw
}

func sameAppRow(a, b appRow) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// freshAppRow completes row (the entry's metadata fields) with the encoded
// Inventory or Delivery, as the book always did.
func (p Policy) freshAppRow(app string, e appEntry, row appRow, previous Apps, at uint64) (appRow, string) {
	var err error
	if e.Delivery != nil {
		d, followErr := e.Delivery.FollowInventory(e.Delivery.Revision(), e.Inventory)
		if followErr != nil {
			return row, "DELIVERY_FOLLOW app=" + app
		}
		e.Delivery = &d
		e, err = captureCDHistory(e, previous.entry(app), at)
		if err != nil || !validCDHistory(e) {
			return row, "CD_HISTORY app=" + app
		}
		row.CDHistory, row.CDHistoryNext = e.CDHistory, e.CDHistoryNext
		row.Delivery, err = d.Encode()
	} else {
		row.Inventory, err = e.Inventory.Encode()
	}
	if err != nil {
		why := err.Error()
		if refusal := e.Inventory.ValidateRefusal(); refusal != "" {
			why = refusal
		}
		return row, "ENCODE app=" + app + ": " + why
	}
	return row, ""
}
