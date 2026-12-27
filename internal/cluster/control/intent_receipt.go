// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/live"
)

// AppRecordKey names the app record a live receipt belongs to.
func AppRecordKey(tenant, app string) string { return appRowKey(appKey(tenant, app)) }

// IntentReceipt builds the live receipt of a user's applied app operation: the
// (ActionID, revision) pair the app record now names, with the result. before
// is the state the operation was submitted against and after one that holds
// it. It reports false for an operation that wrote no pair, or whose pair a
// later one already replaced.
func (p Policy) IntentReceipt(before, after state.State, op UserOperation, result state.Result, at int64) (live.Receipt, bool, error) {
	if result.Code != state.Applied {
		return live.Receipt{}, false, nil
	}
	var target struct{ Tenant, App string }
	if json.Unmarshal(op.Change.Payload, &target) != nil || target.Tenant == "" || target.App == "" {
		return live.Receipt{}, false, nil
	}
	now, err := p.Apps(after)
	if err != nil {
		return live.Receipt{}, false, err
	}
	mark, ok := now.OpOf(target.Tenant, target.App)
	if !ok || mark.ID != OpID(op.Session.User, op.RequestID) {
		return live.Receipt{}, false, nil
	}
	previous, err := p.Apps(before)
	if err != nil {
		return live.Receipt{}, false, err
	}
	var expected uint64
	if old, ok := previous.OpOf(target.Tenant, target.App); ok && old.Revision < mark.Revision {
		expected = old.Revision
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return live.Receipt{}, false, err
	}
	return live.Receipt{Record: AppRecordKey(target.Tenant, target.App), ID: mark.ID.String(), Revision: mark.Revision, Expected: expected, At: at, Result: raw}, true, nil
}
