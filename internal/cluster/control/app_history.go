// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// AppHistorySelection selects one inventory by its existing revision. The
// command's root CAS and committed A1 epoch remain authoritative as well.
type AppHistorySelection struct{ Tenant, App string }

func validCompactedApp(i deployment.Inventory, origin UserOperation, down *UserOperation, summary deployment.OperationSummary) bool {
	return validCompactedAppSource(i, origin, down, nil, summary)
}

func validCompactedAppSource(i deployment.Inventory, origin UserOperation, down *UserOperation, sync *AppDeliverySync, summary deployment.OperationSummary) bool {
	for _, claim := range i.Claims() {
		if !claim.Removed {
			return false
		}
	}
	identity, err := appExecutionOrigin(origin, sync, i.Scope())
	_, active := i.Execution()
	return err == nil && down != nil && !active && i.Quiescent() && summary.ID == identity.Operation && summary.Submitter == identity.Submitter && summary.Epoch == identity.Epoch && summary.Plan != ([32]byte{}) && (sync == nil || summary.Plan == sync.Plan) && summary.Status == "Retired" && i.OperationExpired(identity.Submitter, identity.Epoch)
}

// Why the history of an app cannot be collected now (AppHistoryStatus.Blocked).
const (
	HistoryDenied    = "denied"             // the user may not collect it
	HistoryNotDown   = "not-down"           // the app has not been taken down
	HistoryBusy      = "busy"               // a deployment, takedown or restart is not finished
	HistoryClaims    = "resources-left"     // the app still owns resources
	HistoryBindings  = "bindings-left"      // a binding of the app is live
	HistoryCollected = "collected"          // there is nothing more to collect
	HistoryEpoch     = "ledger-not-renewed" // a submitter's request ledger was not renewed since
	HistoryOther     = "refused"            // the collection fails another of its checks
)

// historyRotation is the entry of q as collecting its history would leave it,
// or why it cannot be collected. rotate-app-history and app-history-status
// judge with this one function.
func (a Apps) historyRotation(expected uint64, c access.Catalog, actor string, shared state.State, q AppHistorySelection) (appEntry, string) {
	entry, ok := a.entries[appKey(q.Tenant, q.App)]
	if !ok {
		return entry, HistoryBusy
	}
	if c.AuthorizeCleanup(actor, q.Tenant, access.Deploy) != nil {
		return entry, HistoryDenied
	}
	if entry.Down == nil {
		return entry, HistoryNotDown
	}
	if _, active := entry.Inventory.Execution(); active || pendingTaskRestarts(entry) || entry.Inventory.Revision() != expected || !entry.Inventory.Quiescent() {
		return entry, HistoryBusy
	}
	// An expired receipt does not close an owned effect. Even retained resources
	// stay ineligible; the collector never removes claims, recipes or proofs.
	for _, claim := range entry.Inventory.Claims() {
		if !claim.Removed {
			return entry, HistoryClaims
		}
	}
	for _, binding := range a.bindings.Live() {
		use := binding.Needs().Use
		if use.Tenant == q.Tenant && use.App == q.App {
			return entry, HistoryBindings
		}
	}
	if entry.Compacted != nil {
		return entry, HistoryCollected
	}
	identity, err := appExecutionOrigin(entry.Origin, entry.Sync, entry.Inventory.Scope())
	if err != nil {
		return entry, HistoryBusy
	}
	summary, found := entry.Inventory.Operation(identity.Operation)
	if !found || summary.Status != "Retired" {
		return entry, HistoryBusy
	}
	var next deployment.Inventory
	if entry.Delivery != nil {
		// Rotate the same Delivery authority so compacted success/failure and
		// retired/abandoned transition IDs retain their committed epoch fence.
		d, rotateErr := entry.Delivery.RotateWindow(entry.Delivery.Revision(), c, actor, shared)
		err = rotateErr
		if err == nil {
			entry.Delivery, next = &d, d.Inventory()
		}
	} else {
		next, err = entry.Inventory.RotateWindow(expected, c, actor, shared)
	}
	var input *deployment.InputError
	if errors.As(err, &input) && input.Code == "COMMITTED_EPOCH_REQUIRED" {
		return entry, HistoryEpoch
	}
	if err != nil || next.Revision() == expected || !validCompactedAppSource(next, entry.Origin, entry.Down, entry.Sync, summary) {
		return entry, HistoryOther
	}
	// Keep the current signed execution anchor's result. A CD registration and
	// its current selection remain distinct; neither signature is rewritten.
	entry.Inventory, entry.Compacted = next, &summary
	// The existing all-closed/expired-window gate also protects source bytes.
	// Never reset LastVersion: a later acceptance cannot reuse a reclaimed ID.
	entry.Versions = nil
	return entry, ""
}

func (a Apps) rotateHistory(expected uint64, c access.Catalog, actor string, shared state.State, q AppHistorySelection) (Apps, error) {
	entry, blocked := a.historyRotation(expected, c, actor, shared, q)
	if blocked != "" {
		return a, ErrCatalog
	}
	entries := make(map[string]appEntry, len(a.entries))
	for key, old := range a.entries {
		entries[key] = old
	}
	entries[appKey(q.Tenant, q.App)] = entry
	a.entries = entries
	return a, nil
}

// AppHistoryStatus is the answer of app-history-status: the revision
// rotate-app-history expects, and why it would be refused now ("" = it would
// apply).
type AppHistoryStatus struct {
	Schema   int
	Revision uint64
	Blocked  string
}

func (p Policy) AppHistoryStatus(s state.State, session access.Session, at int64, tenant, app string) (AppHistoryStatus, error) {
	entry, err := p.appSourceEntry(s, session, at, tenant, AppSourceSelection{App: app})
	if err != nil {
		return AppHistoryStatus{}, err
	}
	current, err := p.Current(s)
	if err != nil {
		return AppHistoryStatus{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return AppHistoryStatus{}, err
	}
	a, err := current.readOnlyApps(s)
	if err != nil {
		return AppHistoryStatus{}, err
	}
	out := AppHistoryStatus{Schema: 1, Revision: entry.Inventory.Revision()}
	_, out.Blocked = a.historyRotation(out.Revision, c, session.User, s, AppHistorySelection{Tenant: tenant, App: app})
	if entry.Delivery != nil && c.AuthorizeCleanup(session.User, tenant, access.ManageCD) != nil {
		out.Blocked = HistoryDenied
	}
	return out, nil
}
