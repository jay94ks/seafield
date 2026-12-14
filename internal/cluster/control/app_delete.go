// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// AppDelete removes the record of an app that is down (buildinfo.AppDeleteV1).
// The change's Expected is the inventory revision the person saw.
type AppDelete struct{ Tenant, App string }

// AppDeleteView is what deleting an app would do: the revision to send, what
// blocks it (each entry names the blocker and the command that clears it),
// the volumes the app owns, and what is removed and kept. It is a read; a
// refused delete writes nothing.
type AppDeleteView struct {
	Tenant, App string
	Revision    uint64
	Blockers    []string `json:",omitempty"`
	// Volumes are the app's own retained volumes (the only blockers
	// `sfcli app delete --with-volumes` may clear).
	Volumes []string `json:",omitempty"`
	Removes []string `json:",omitempty"`
	Keeps   []string `json:",omitempty"`
}

// appDeleteView judges whether app can be deleted from committed state only,
// so every node and the dry run agree.
func (a Apps) appDeleteView(v Volumes, tenant, app string) (AppDeleteView, bool) {
	out := AppDeleteView{Tenant: tenant, App: app}
	entry, ok := a.entries[appKey(tenant, app)]
	if !ok {
		return out, false
	}
	i := entry.Inventory
	out.Revision = i.Revision()
	block := func(format string, args ...any) { out.Blockers = append(out.Blockers, fmt.Sprintf(format, args...)) }
	switch {
	case entry.Standalone != nil:
		block("%s is a standalone container: it ends with its own lifetime ('sfcli standalone remove')", app)
	case entry.Down == nil:
		block("the app is not down: sfcli app down %s", app)
	}
	if e, active := i.Execution(); active {
		block("open execution %s: sfcli op show %s", e.ActiveOperation(), e.ActiveOperation())
	}
	if r, retiring := i.Retirement(); retiring {
		block("retirement %s is still running: sfcli op resume %s", r.ID, r.ID)
	}
	if i.OpenOldForm() {
		block("an old-form execution is still open: sfcli app show %s", app)
	}
	if pendingTaskRestarts(entry) {
		block("a task restart is pending: sfcli app show %s", app)
	}
	if entry.PendingSync != nil || entry.DeliveryInput != nil || entry.Delivery != nil && !entry.Delivery.Quiescent() {
		block("a CD sync is pending: sfcli cd show %s", app)
	}
	if !i.Quiescent() && len(out.Blockers) == 0 {
		block("the app still has open work: sfcli app show %s", app)
	}
	for _, upload := range a.uploads {
		if upload.Tenant == tenant && upload.App == app {
			block("upload %s is open: sfcli op show %s, then finish or abort it", upload.ID, upload.ID)
		}
	}
	for _, binding := range a.bindings.Live() {
		if use := binding.Needs().Use; use.Tenant == tenant && use.App == app {
			block("a binding of the app is still live: sfcli app show %s", app)
			break
		}
	}
	owned := v.ownedBy(tenant, app)
	for _, claim := range i.Claims() {
		if reason := claimDeleteBlocker(app, claim); reason != "" {
			block("%s", reason)
		}
	}
	for _, id := range owned {
		out.Volumes = append(out.Volumes, id)
		block("volume %s of the app still holds its data: sfcli volume delete %s/%s (or sfcli app delete --with-volumes %s)", id, app, id, app)
	}
	out.Removes = []string{fmt.Sprintf("app record %s/%s at revision %d: history, versions, CD policy, sync and consents", tenant, app, out.Revision)}
	for _, key := range a.appDeleteNamespaces(tenant, app) {
		out.Removes = append(out.Removes, "namespace "+key)
	}
	out.Keeps = append(out.Keeps, "volumes, networks, secrets and routes that another app names (only this app's own record of them goes)")
	slices.Sort(out.Volumes)
	return out, true
}

// ownedBy are the ids of the volumes of tenant/app in the registry.
func (v Volumes) ownedBy(tenant, app string) []string {
	var ids []string
	for _, e := range v.entries {
		if s := e.State.Scope(); s.Tenant == tenant && s.App == app && s.Registry == "" && s.Images == "" {
			ids = append(ids, s.ID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// AppDeleteView reads what deleting tenant/app would do (the dry run).
func (p Policy) AppDeleteView(s state.State, c access.Catalog, actor, tenant, app string) (AppDeleteView, error) {
	if tenant == "" || app == "" || c.Authorize(actor, tenant, access.Deploy, "") != nil {
		return AppDeleteView{}, access.ErrDenied
	}
	a, err := p.Apps(s)
	if err != nil {
		return AppDeleteView{}, err
	}
	v, err := p.Volumes(s)
	if err != nil {
		return AppDeleteView{}, err
	}
	view, found := a.appDeleteView(v, tenant, app)
	if !found {
		return view, ErrCatalog
	}
	return view, nil
}

// deleteApp removes the entry of q when nothing blocks it.
func (a Apps) deleteApp(v Volumes, q AppDelete) (Apps, AppDeleteView, bool) {
	view, found := a.appDeleteView(v, q.Tenant, q.App)
	if !found || len(view.Blockers) != 0 {
		return a, view, false
	}
	entries := make(map[string]appEntry, len(a.entries))
	for key, old := range a.entries {
		if key != appKey(q.Tenant, q.App) {
			entries[key] = old
		}
	}
	a.entries = entries
	return a, view, true
}

// appDeleteRefusal is the person-readable reason a delete is refused.
func appDeleteRefusal(view AppDeleteView) string {
	return "the app cannot be deleted: " + strings.Join(view.Blockers, "; ")
}

// appDeleteNamespaces are the keys of the app's retained namespace claims:
// its own vault declaration record (no values; the vault book is not
// touched). delete-app removes them in the same patch, because a goal object
// with no claim left is an unbound-goal invariant failure.
func (a Apps) appDeleteNamespaces(tenant, app string) []string {
	entry, ok := a.entries[appKey(tenant, app)]
	if !ok {
		return nil
	}
	var keys []string
	for _, claim := range entry.Inventory.Claims() {
		if claim.Retained && !claim.Removed && claim.Step.Kind == "namespace" {
			keys = append(keys, claim.Step.Key)
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// claimDeleteBlocker says why one claim keeps the app from being deleted, or
// "" when it does not. A retained volume is judged by the volumes that the
// app owns and a retained namespace goes with the record (appDeleteNamespaces);
// any other retained kind has no removal path, so it blocks.
func claimDeleteBlocker(app string, claim deployment.Claim) string {
	switch {
	case claim.Removed:
		return ""
	case claim.Retained && (claim.Step.Kind == "volume" || claim.Step.Kind == "namespace"):
		return ""
	case claim.Retained:
		return fmt.Sprintf("retained %s %s still holds data nobody deleted and no command removes it", claim.Step.Kind, claim.Step.Key)
	}
	return fmt.Sprintf("%s %s is not closed yet: sfcli app show %s", claim.Step.Kind, claim.Step.Key, app)
}

// admitAppDeletePatch admits exactly the namespace keys of the app a
// delete-app removes. handled is false for every other Apps command.
func (p Policy) admitAppDeletePatch(s state.State, cmd state.Command, keys []string) (ok, handled bool) {
	current, err := p.Current(s)
	if err != nil {
		return false, false
	}
	c, err := current.Catalog(s)
	if err != nil {
		return false, false
	}
	op, err := current.Operation(c, cmd, false)
	if err != nil || op.Change.Action != "delete-app" {
		return false, false
	}
	var v AppDelete
	if canonical(op.Change.Payload, &v) != nil {
		return false, true
	}
	a, err := current.readOnlyApps(s)
	if err != nil {
		return false, true
	}
	allowed := a.appDeleteNamespaces(v.Tenant, v.App)
	for _, key := range keys {
		if !slices.Contains(allowed, key) {
			return false, true
		}
	}
	return true, true
}
