// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// The app's Auto records in the ingress tree follow its deployment without
// a signed tree change (handoff 2.A, agreed with the ingress thread
// 2026-11-29): a node reports "sync the Auto records of this app" and the
// FSM derives the ops itself from the committed app record. The app book
// already authorized the deployment (Deploy, CD or a standalone's own
// lifetime), so the report carries no ops and no user; the same report
// twice changes nothing. A refusal (INGRESS_MANUAL_CONFLICT,
// INGRESS_SLOT_TAKEN) leaves the tree as it is and is kept in AutoStatus,
// where the app's ingress step and plan read it.

// IngressTreeAutoReport asks the FSM to bring one app's Auto records in
// line with its settled ingress step. Expected is the book's root revision
// (the module CAS); AppRevision the app record revision the reporter saw,
// so a report for an older record is refused instead of undoing a newer
// one.
type IngressTreeAutoReport struct {
	Schema              uint8
	Cluster, Owner      [32]byte
	Tenant, App         string
	AppRevision         uint64
	Expected, Epoch, At uint64
	Signature           []byte
}

// IngressTreeAutoStatus is the last sync of one app ("tenant/app"): the app
// record revision it derived from, the tree revision it wrote at (0 when it
// was refused) and the INGRESS_* code of a refusal.
type IngressTreeAutoStatus struct {
	AppRevision uint64
	Revision    uint64 `json:",omitempty"`
	Code        string `json:",omitempty"`
}

// IngressTreeAuto is Last for an Auto sync (no user operation).
type IngressTreeAuto struct {
	Tenant, App string
	AppRevision uint64
}

func IngressTreeAutoReportBytes(r IngressTreeAutoReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-ingress-tree-auto-1\x00"), raw...)
}

func (r IngressTreeAutoReport) Command() (state.Command, error) {
	return r.CommandWith(buildinfo.Features{})
}

// CommandWith is the report's entry with the X10 features the leader
// writes into it (none in 0.1.0: weights are the baseline). The features are outside
// the node's signature but inside the entry digest, so the request id
// follows them.
func (r IngressTreeAutoReport) CommandWith(features buildinfo.Features) (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Owner[:]), Epoch: r.Epoch, Key: IngressTreeKey, Expected: r.Expected, Value: string(raw), Features: features}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

func ingressAutoKey(tenant, app string) string { return tenant + "/" + app }

// ingressAutoReport checks a report command: shape, signature, member.
func (p Policy) ingressAutoReport(s state.State, cmd state.Command) (IngressTreeAutoReport, error) {
	var r IngressTreeAutoReport
	if cmd.Kind != state.ModuleReport || cmd.Key != IngressTreeKey || canonical([]byte(cmd.Value), &r) != nil || r.Schema != 1 || r.Cluster != p.Cluster || r.Epoch != s.ModuleEpoch() || r.At == 0 || r.At > math.MaxInt64 || !lifecycle.ValidID(r.Tenant) || !lifecycle.ValidID(r.App) || !ed25519.Verify(r.Owner[:], IngressTreeAutoReportBytes(r), r.Signature) {
		return r, ErrCatalog
	}
	// X10: features the leader writes into the entry are not in the
	// signed report.
	want, err := r.CommandWith(cmd.Features)
	if err != nil || cmd != want {
		return r, ErrCatalog
	}
	d, err := p.Members(s)
	if err != nil || !d.MemberKey(r.Owner) {
		return r, access.ErrDenied
	}
	return r, nil
}

// ResolveIngressTreeAutoReport is the leader's admission of a node's report.
func (p Policy) ResolveIngressTreeAutoReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	var r IngressTreeAutoReport
	if canonical(raw, &r) != nil || r.Owner != caller {
		return state.Command{}, access.ErrDenied
	}
	cmd, err := r.Command()
	if err != nil {
		return cmd, err
	}
	_, err = p.ingressAutoReport(s, cmd)
	return cmd, err
}

// IngressAutoPlan is what an Auto sync of one app would do now.
type IngressAutoPlan struct {
	Tenant, App string
	AppRevision uint64
	Ops         []tree.Op
	Result      tree.Result
	Code        string
	// InSync is true when the sync would write nothing: the records match
	// and AutoStatus already has this outcome. The app revision moves with
	// every step of the app, so it alone never asks for a write.
	InSync bool
}

// ingressAutoActor is the definition actor of an app: By app/<name>, or
// standalone/<name> for a progressive app.
func ingressAutoActor(tenant, scope, by string, revision uint64) tree.Actor {
	return tree.Actor{Owner: tree.Owner{Kind: tree.OwnerApp, Tenant: tenant, App: scope}, Auto: &tree.Auto{By: by, Revision: revision}}
}

// planIngressAuto derives the ops of one app and applies them at the next
// revision. An app that is gone, down or being removed asks for no slot,
// so its Auto records go (removal is never refused). weights
// gives the lines' weights to the entries and a weighted rotation to the
// slot (always on in 0.1.0, the baseline).
func (p Policy) planIngressAuto(s state.State, book IngressTreeState, tenant, scope string, weights bool) (IngressAutoPlan, error) {
	out := IngressAutoPlan{Tenant: tenant, App: scope}
	apps, err := p.Apps(s)
	if err != nil {
		return out, err
	}
	by := "app/" + scope
	var want []deploymentAutoSlot
	if entry, ok := apps.entries[appKey(tenant, scope)]; ok {
		out.AppRevision = entry.Inventory.Revision()
		standalone := ""
		if entry.Standalone != nil {
			standalone, by = entry.Standalone.Name, "standalone/"+entry.Standalone.Name
		}
		if entry.Down == nil && (entry.Standalone == nil || entry.Standalone.Cleanup == nil) {
			slots, err := entry.Inventory.IngressAutoSlots(standalone, weights)
			var input *deployment.InputError
			if weights && errors.As(err, &input) {
				// A refused weight leaves the tree as it is (AutoStatus).
				out.Code = input.Code + ":" + strings.TrimPrefix(input.Path, "x-sfc.ingress ")
				status, had := book.AutoStatus[ingressAutoKey(tenant, scope)]
				out.InSync = had && status.Code == out.Code && status.AppRevision == out.AppRevision
				return out, nil
			}
			if err != nil {
				return out, err
			}
			for _, sl := range slots {
				want = append(want, deploymentAutoSlot{sl.Address, sl.Entries, sl.Rotation})
			}
		}
	}
	owner := tree.Owner{Kind: tree.OwnerApp, Tenant: tenant, App: scope}
	wanted := map[string]bool{}
	for _, w := range want {
		wanted[tree.SlotID(w.address, false, "")] = true
		if have, ok := book.Tree.Slots[tree.SlotID(w.address, false, "")]; ok && sameAutoSlot(have, by, w, weights) {
			continue
		}
		value, _ := json.Marshal(tree.SlotValue{Kind: tree.SlotBalance, Entries: w.entries, Rotation: w.rotation})
		out.Ops = append(out.Ops, tree.Op{Op: tree.OpSlotAdd, Address: w.address.String(), Value: value})
	}
	key := tree.MaintenanceKey(tenant, scope)
	_, maintained := book.Tree.Maintenance[key]
	// In maintenance an app that is down, or whose deploy has not succeeded,
	// keeps the slots it has, so its addresses still answer with the notice.
	if entry, ok := apps.entries[appKey(tenant, scope)]; ok && maintained && unsettledApp(entry) {
		for id, sl := range book.Tree.Slots {
			if sl.Owner == owner && sl.Auto != nil {
				wanted[id] = true
			}
		}
	}
	var stale []string
	for id, sl := range book.Tree.Slots {
		if sl.Owner == owner && sl.Auto != nil && !wanted[id] {
			stale = append(stale, id)
			if out.AppRevision == 0 {
				// A gone app: remove as the definition that wrote them.
				by = sl.Auto.By
			}
		}
	}
	slices.Sort(stale)
	for _, id := range stale {
		out.Ops = append(out.Ops, tree.Op{Op: tree.OpSlotRemove, Slot: id})
	}
	// A removed app takes its maintenance record with it.
	if maintained && out.AppRevision == 0 {
		out.Ops = append(out.Ops, tree.Op{Op: tree.OpMaintenanceClear, Address: key})
	}
	status, had := book.AutoStatus[ingressAutoKey(tenant, scope)]
	if len(out.Ops) == 0 {
		// A gone app's status goes once its records are gone.
		out.InSync = !had || status.Code == "" && out.AppRevision != 0
		return out, nil
	}
	r, err := tree.Apply(book.Tree, ingressAutoActor(tenant, scope, by, out.AppRevision), out.Ops, book.Revision+1)
	if err != nil {
		out.Code = IngressTreeCode(err)
		if out.Code == "" {
			return out, err
		}
		out.InSync = had && status.Code == out.Code
		return out, nil
	}
	out.Result = r
	out.InSync = len(r.Changed) == 0 && (!had || status.Code == "")
	return out, nil
}

// unsettledApp reports that the app is down or its last deploy has not
// succeeded.
func unsettledApp(e appEntry) bool {
	return e.Down != nil || appView(e, e.Inventory.Scope()).Operation.Status != "Succeeded"
}

// sameAutoSlot reports whether slot s is already what the definition by
// writes (entry on/off is the slot's own state). In weights mode the
// weights and the rotation are the app.yaml's too.
func sameAutoSlot(s tree.Slot, by string, w deploymentAutoSlot, weights bool) bool {
	if s.Auto == nil || s.Auto.By != by || s.Kind != tree.SlotBalance || !sameEntries(s.Entries, w.entries) {
		return false
	}
	if !weights {
		return true
	}
	if !reflect.DeepEqual(s.Rotation, w.rotation) {
		return false
	}
	for i := range w.entries {
		if s.Entries[i].Weight != w.entries[i].Weight {
			return false
		}
	}
	return true
}

type deploymentAutoSlot struct {
	address  tree.Address
	entries  []tree.Entry
	rotation *tree.Rotation
}

// PlanIngressAuto is the Auto sync of one app (scope) on the committed tree,
// for the sender and for plan previews. weights is weights mode (always
// on in 0.1.0, the baseline).
func (p Policy) PlanIngressAuto(s state.State, tenant, scope string, weights bool) (IngressAutoPlan, error) {
	book, err := p.IngressTree(s)
	if err != nil {
		return IngressAutoPlan{}, err
	}
	return p.planIngressAuto(s, book, tenant, scope, weights)
}

// IngressAutoApps are the apps whose Auto records may need a sync: every
// app record, every app scope that still owns Auto records, and every
// scope with a status.
func (p Policy) IngressAutoApps(s state.State) ([][2]string, error) {
	apps, err := p.Apps(s)
	if err != nil {
		return nil, err
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, err
	}
	seen := map[[2]string]bool{}
	for _, e := range apps.entries {
		scope := e.Inventory.Scope()
		seen[[2]string{scope.Tenant, scope.App}] = true
	}
	for _, sl := range book.Tree.Slots {
		if sl.Owner.Kind == tree.OwnerApp && sl.Auto != nil {
			seen[[2]string{sl.Owner.Tenant, sl.Owner.App}] = true
		}
	}
	for key := range book.Tree.Maintenance {
		if tenant, app, ok := strings.Cut(key, "/"); ok {
			seen[[2]string{tenant, app}] = true
		}
	}
	// A status outlives its slots (a down app keeps it); it goes with the
	// app record, so a removed app is listed until its status is gone.
	for key := range book.AutoStatus {
		if tenant, app, ok := strings.Cut(key, "/"); ok {
			seen[[2]string{tenant, app}] = true
		}
	}
	out := slices.Collect(maps.Keys(seen))
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[0]+"/"+a[1], b[0]+"/"+b[1]) })
	return out, nil
}

func (p Policy) reduceIngressTreeAuto(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	r, err := p.ingressAutoReport(s, cmd)
	if err != nil {
		return nil, state.Forbidden
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, state.Invalid
	}
	plan, err := p.planIngressAuto(s, book, r.Tenant, r.App, true)
	if err != nil {
		return nil, state.Invalid
	}
	if plan.AppRevision != r.AppRevision || plan.InSync {
		return nil, state.ConditionFailed
	}
	next := book.Revision + 1
	statuses := maps.Clone(book.AutoStatus)
	if statuses == nil {
		statuses = map[string]IngressTreeAutoStatus{}
	}
	key := ingressAutoKey(r.Tenant, r.App)
	out := IngressTreeState{Revision: next, Roots: maps.Clone(book.Roots), Tree: book.Tree, Last: book.Last, AutoStatus: statuses}
	if plan.Code != "" {
		statuses[key] = IngressTreeAutoStatus{AppRevision: plan.AppRevision, Code: plan.Code}
		return p.writeIngressTree(s, out)
	}
	for _, id := range plan.Result.Changed {
		for _, o := range ingressOwners(book.Tree, plan.Result.Tree, id) {
			out.Roots[ingressScopeOf(o)] = next
		}
	}
	if plan.AppRevision == 0 {
		delete(statuses, key)
	} else {
		statuses[key] = IngressTreeAutoStatus{AppRevision: plan.AppRevision, Revision: next}
	}
	if len(plan.Result.Changed) != 0 {
		out.Tree = plan.Result.Tree
		out.Last = &IngressTreeLast{Auto: &IngressTreeAuto{Tenant: r.Tenant, App: r.App, AppRevision: plan.AppRevision}, From: book.Revision, To: next, Changed: plan.Result.Changed, Warnings: plan.Result.Warnings}
	}
	return p.writeIngressTree(s, out)
}

// IngressLineTeardown is what taking down the ingress of a line that left the
// file waits on (Inventory.ClosingLine): the tree holds no Auto slot of the
// app at an address only the closing lines asked for. Revision is then the
// tree revision the live ingress nodes must reach, 0 when there is nothing
// to wait for (a moved line keeps its address in the tree).
func (p Policy) IngressLineTeardown(s state.State, tenant, scope string) (removed bool, revision uint64, err error) {
	apps, err := p.Apps(s)
	if err != nil {
		return false, 0, err
	}
	entry, ok := apps.entries[appKey(tenant, scope)]
	if !ok {
		return true, 0, nil
	}
	gone, err := entry.Inventory.ClosingAddresses()
	if err != nil || len(gone) == 0 {
		return err == nil, 0, err
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return false, 0, err
	}
	// In maintenance the slots of a removed line stay until the deploy
	// succeeds, and the notice answers them.
	if m, on := book.Tree.Maintenance[tree.MaintenanceKey(tenant, scope)]; on && unsettledApp(entry) {
		return true, m.Revision, nil
	}
	owner := tree.Owner{Kind: tree.OwnerApp, Tenant: tenant, App: scope}
	for _, address := range gone {
		if have, ok := book.Tree.Slots[tree.SlotID(address, false, "")]; ok && have.Owner == owner && have.Auto != nil {
			return false, 0, nil
		}
	}
	status, had := book.AutoStatus[ingressAutoKey(tenant, scope)]
	switch {
	case !had:
		return true, 0, nil
	case status.Code != "" || status.Revision == 0:
		// The last sync wrote no revision: the current one covers the removal.
		return true, book.Revision, nil
	}
	return true, status.Revision, nil
}

// IngressAutoTeardown is what taking an app's Tasks down waits on (handoff
// 2.A.5): the leader's Auto sync removes the Auto slots of an app that is
// down or a standalone in cleanup, and a Task goes only after the live
// ingress nodes serve a tree without them. Removed is false while the tree
// still holds one of the app's Auto slots; Revision is then the tree
// revision the nodes must reach (the sync that removed them), 0 when there
// is nothing to wait for. An app that is not going (a CD replacement
// retires old Tasks while the app keeps its slots) never waits here.
func (p Policy) IngressAutoTeardown(s state.State, tenant, scope string) (removed bool, revision uint64, err error) {
	apps, err := p.Apps(s)
	if err != nil {
		return false, 0, err
	}
	entry, ok := apps.entries[appKey(tenant, scope)]
	if ok && entry.Down == nil && (entry.Standalone == nil || entry.Standalone.Cleanup == nil) {
		return true, 0, nil
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return false, 0, err
	}
	// Down in maintenance the app keeps its slots, and the notice answers
	// them: the nodes only have to serve the maintenance.
	if m, on := book.Tree.Maintenance[tree.MaintenanceKey(tenant, scope)]; on && ok && entry.Down != nil {
		return true, m.Revision, nil
	}
	owner := tree.Owner{Kind: tree.OwnerApp, Tenant: tenant, App: scope}
	for _, sl := range book.Tree.Slots {
		if sl.Owner == owner && sl.Auto != nil {
			return false, 0, nil
		}
	}
	status, had := book.AutoStatus[ingressAutoKey(tenant, scope)]
	if had && status.Code != "" {
		// A refusal still on record: the next sync clears it.
		return false, 0, nil
	}
	return true, status.Revision, nil
}
