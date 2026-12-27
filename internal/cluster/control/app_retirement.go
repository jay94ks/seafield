// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/tenancy"
)

type AppRetirementProgress struct {
	Phase     string                       `json:",omitempty"`
	Gone      []byte                       `json:",omitempty"`
	Retained  *deployment.RetainReceipt    `json:",omitempty"`
	DNS       *services.ReferenceClose     `json:",omitempty"`
	Addresses []services.AddressOwnerClose `json:",omitempty"`
	Network   *tenancy.NetworkClosure      `json:",omitempty"`
}

func validRetirementReport(r AppProgress) bool {
	if r.Retire == nil || r.Observation != nil || r.Release != nil || r.Volume != nil {
		return false
	}
	p := r.Retire
	if r.Action != "retire-gone" && (p.DNS != nil || p.Network != nil) || r.Action != "retire-addresses" && len(p.Addresses) != 0 {
		return false
	}
	switch r.Action {
	case "retire-dns":
		return r.Key != "" && p.Phase == "" && len(p.Gone) == 0 && p.Retained == nil
	case "retire-addresses":
		return r.Key != "" && (p.Phase == "fence" && len(p.Addresses) == 0 || p.Phase == "abandon" && len(p.Addresses) == 0 || p.Phase == "release" && len(p.Addresses) > 0 && len(p.Addresses) <= 16) && len(p.Gone) == 0 && p.Retained == nil
	case "retire-send", "retire-unknown", "retire-collect":
		return r.Key != "" && (p.Phase == "drain" || p.Phase == "proof" || p.Phase == "delete") && len(p.Gone) == 0 && p.Retained == nil
	case "retire-gone":
		return r.Key != "" && p.Phase == "" && len(p.Gone) == ed25519.SignatureSize && p.Retained == nil
	case "retire-retain":
		return r.Key != "" && p.Phase == "" && len(p.Gone) == 0 && p.Retained != nil
	case "retire-abandoned":
		return r.Key != "" && p.Phase == "" && len(p.Gone) == 0 && p.Retained == nil
	case "retire-finish":
		return r.Key == "" && p.Phase == "" && len(p.Gone) == 0 && p.Retained == nil
	}
	return false
}
func (p Policy) validateAppDown(i deployment.Inventory, origin UserOperation, op *UserOperation) error {
	return p.validateAppDownTarget(i, origin, op, appDownTarget(origin), "")
}
func (p Policy) validateAppDownTarget(i deployment.Inventory, origin UserOperation, op *UserOperation, target [32]byte, retirementID string) error {
	r, retiring := i.Retirement()
	if op == nil {
		if retiring && !r.KeepExecution {
			return ErrCatalog
		}
		return nil
	}
	var down AppDown
	if op.Change.Action == AdoptAppAction {
		// An adopted app is declared and not running: nothing retires.
		if _, active := i.Execution(); active || retiring || op.VerifyOriginal(p.Cluster) != nil {
			return ErrCatalog
		}
		return nil
	}
	cmd, err := EntryCommand(*op)
	scope := i.Scope()
	expected := op.Change.Expected
	if op.Change.Action == "begin-volume-move" || op.Change.Action == "drain-node" {
		down, expected, err = moveAppRetirement(*op, scope)
	} else if op.Change.Action != "down-app" || canonical(op.Change.Payload, &down) != nil {
		return ErrCatalog
	}
	if err != nil || op.VerifyOriginal(p.Cluster) != nil || down.Tenant != scope.Tenant || down.App != scope.App || down.Operation == "" {
		return ErrCatalog
	}
	if AppDownCASAllowed(op.Change) && (down.Target == nil || *down.Target != target || expected > i.Revision()) {
		return ErrCatalog
	}
	if retiring {
		positionOK := r.Revision == expected+1
		if (op.Change.Action == "begin-volume-move" || op.Change.Action == "drain-node") || AppDownCASAllowed(op.Change) {
			positionOK = r.Revision > expected
		}
		id := down.Operation
		if retirementID != "" {
			id = retirementID
			positionOK = r.Revision > expected
		}
		if !r.Down || r.ID != id || r.Actor != op.Session.User || r.Submitter != cmd.Actor || r.Epoch != cmd.Epoch || !positionOK {
			return ErrCatalog
		}
	} else if _, active := i.Execution(); active {
		return ErrCatalog
	}
	return nil
}

// AppStartFailure is one Task that cannot start. NextAt is when the next try
// may be planned, 0 while one is running.
type AppStartFailure struct {
	Task, Node, Reason string
	NextAt             uint64 `json:",omitempty"`
}

func appStartFailures(entry appEntry) []AppStartFailure {
	if entry.Down != nil {
		return nil
	}
	var out []AppStartFailure
	for _, row := range entry.TaskRestarts {
		if row.AppPolicy == nil || row.Failure == "" {
			continue
		}
		t := row.Plan.Container
		if !slices.ContainsFunc(entry.Inventory.Claims(), func(c deployment.Claim) bool {
			c = entry.observed(c)
			return c.Step.Key == t.Instance && !c.Removed && c.Result.Generation == t.Generation && c.Observation != nil && c.Observation.Exit != nil && c.Observation.Native == t.NativeID
		}) {
			continue
		}
		f := AppStartFailure{Task: t.Instance, Node: t.Node, Reason: row.Failure}
		if row.Control != nil && row.Control.Terminal() {
			f.NextAt = row.At + AppStartDelay(row.Tries)
		}
		out = append(out, f)
	}
	return out
}

func appView(entry appEntry, scope deployment.AppScope) AppView {
	i := entry.Inventory
	active, ok := i.Active()
	if !ok {
		if origin, err := appExecutionOrigin(entry.Origin, entry.Sync, scope); err == nil {
			active, _ = i.Operation(origin.Operation)
		}
	}
	if !ok && entry.Compacted != nil {
		active = *entry.Compacted
	}
	v := AppView{Tenant: scope.Tenant, App: scope.App, Deployment: scope.Deployment, Revision: i.Revision(), Operation: active, Claims: i.ClaimCount(), CannotStart: appStartFailures(entry)}
	if target := entry.beginTarget(); target != ([32]byte{}) {
		v.BeginTarget = &target
	}
	if execution, exists := i.Execution(); exists {
		v.Facts = execution.Facts()
		v.OpenOldForm = i.OpenOldForm()
		if replacement, ok := execution.Replacement(); ok {
			v.Replacement = &replacement
			if retirement, pending := i.Retirement(); pending && retirement.KeepExecution {
				v.Retirement = &AppRetirementStatus{ID: retirement.ID, Status: "Retiring"}
			}
		}
	}
	v.CD = appCDView(entry)
	v.Adopted = entry.Adopted
	if v.CD != nil && v.CD.Transition != nil && entry.Down == nil {
		status := "Retiring"
		if v.CD.Transition.Phase == "ready" {
			status = "Retired"
		}
		v.Retirement = &AppRetirementStatus{ID: v.CD.Transition.Selection.Operation, Status: status}
	}
	if entry.Down != nil {
		var down AppDown
		if entry.Down.Change.Action == "begin-volume-move" || entry.Down.Change.Action == "drain-node" {
			down, _, _ = moveAppRetirement(*entry.Down, i.Scope())
		} else if entry.Down.Change.Action == AdoptAppAction {
			q, _ := appAdoptOf(entry.Down.Change)
			down.Operation = q.Operation
		} else {
			_ = canonical(entry.Down.Change.Payload, &down)
		}
		status := "Retired"
		if _, retiring := i.Retirement(); retiring {
			status = "Retiring"
		}
		v.Retirement = &AppRetirementStatus{ID: down.Operation, Status: status}
	}
	if validStandaloneCleanup(entry) {
		q := *entry.Standalone.Cleanup
		status := "Retired"
		if _, ok := i.Retirement(); ok {
			status = "Retiring"
		}
		v.Retirement = &AppRetirementStatus{ID: standalonePolicyID(q), Status: status}
	}
	if v.Retirement != nil {
		if retirement, found := i.Retirement(); found {
			v.Retirement.Waiting = cleanupAgain(i, retirement)
			for _, target := range retirement.Targets {
				if target.Closed || !i.CanRetire(target.Original.Step.Key) {
					continue
				}
				for _, phase := range []string{"drain", "proof", "delete"} {
					m, found := i.Removal(target.Original.Step.Key, phase)
					if found && m.Result == nil && m.Journal.Pending != nil && m.Journal.Pending.Phase == reconcile.RecoveryRequired {
						v.Retirement.Pending = &AppRetirementPending{Retirement: retirement.ID, Key: target.Original.Step.Key, Phase: phase, Request: m.Command.RequestID, Command: state.Digest(m.Command), ReplayAuthorized: m.Dispatchable()}
						break
					}
				}
				if v.Retirement.Pending != nil {
					break
				}
			}
		}
	}
	return v
}

// cleanupAgain names the removed server whose node cleanup has to run once
// more: a cleanup let a surge's original go, and the new generation, claimed on
// the same server since, is still open.
func cleanupAgain(i deployment.Inventory, r deployment.RetirementView) string {
	execution, ok := i.Execution()
	if !ok {
		return ""
	}
	for _, t := range r.Targets {
		if t.Closed || t.Abandoned != 0 {
			continue
		}
		stage, found := execution.Stage(t.Original.Step.Key)
		if !found || stage.Previous == nil || stage.Previous.Removal == nil || stage.Previous.Removal.Abandoned == 0 || stage.Previous.Step.Node != t.Original.Step.Node {
			continue
		}
		node := t.Original.Step.Node
		return "server " + node + " was removed and still holds containers of this app; run 'sfcli node cleanup " + node + "' again"
	}
	return ""
}
func (a Apps) Inventory(tenant, app string) (deployment.Inventory, bool) {
	entry, ok := a.lookup(appKey(tenant, app))
	if !ok {
		return deployment.Inventory{}, false
	}
	// An Inventory never changes in place: every change clones the record and
	// returns a new Inventory. So the committed one is returned as it is, and
	// the caller must not change what it points to.
	return entry.Inventory, true
}
func (a Apps) Claim(tenant, app string, ref deployment.ObjectRef) (deployment.Claim, bool) {
	return bindingClaim(a.entry(appKey(tenant, app)), ref)
}
func (p Policy) authorizeAppRemoval(s state.State, entry appEntry) error {
	retirement, retiring := entry.Inventory.Retirement()
	rolling := retiring && retirement.KeepExecution
	if validStandaloneCleanup(entry) {
		return nil
	}
	if entry.Down == nil && entry.PendingSync == nil && !rolling {
		return access.ErrDenied
	}
	c, err := p.Catalog(s)
	if err != nil {
		return err
	}
	op := entry.Down
	if op == nil {
		op = &entry.Origin
		if entry.PendingSync != nil && entry.PendingSync.User != nil {
			op = entry.PendingSync.User
		}
		if rolling && entry.Sync != nil && entry.Sync.User != nil {
			op = entry.Sync.User
		}
	}
	return c.AuthorizeAcceptedCleanup(op.Session, p.Cluster, op.At, entry.Inventory.Scope().Tenant, access.Deploy)
}
func (p Policy) reduceAppRetirement(s state.State, r AppProgress, a Apps, entry appEntry) (map[string][]byte, state.Code) {
	retirement, ok := entry.Inventory.Retirement()
	acceptedAt := uint64(entry.Origin.At)
	if entry.Down != nil {
		acceptedAt = uint64(entry.Down.At)
	}
	if entry.PendingSync != nil && entry.PendingSync.User != nil {
		acceptedAt = uint64(entry.PendingSync.User.At)
	}
	if entry.PendingSync != nil && entry.PendingSync.Member != nil {
		acceptedAt = entry.PendingSync.Member.At
	}
	if !ok || retirement.ID != r.Operation || entry.Down == nil && entry.PendingSync == nil && !validStandaloneCleanup(entry) && !retirement.KeepExecution || r.At < acceptedAt {
		return state.Refuse("the report is not for the app's current retirement")
	}
	c, err := p.Catalog(s)
	if err != nil {
		return p.noteAt(state.Invalid)
	}
	if r.Action == "retire-send" && p.authorizeAppRemoval(s, entry) != nil {
		p.note("retire-send of " + r.Key + ": the retirement's actor may not remove it")
		return p.noteAt(state.Forbidden)
	}
	i := entry.Inventory
	var extra map[string][]byte
	switch r.Action {
	case "retire-dns":
		return p.retireAppDNS(s, r, a, entry)
	case "retire-addresses":
		return p.retireAppAddresses(s, r, a, entry)
	case "retire-send":
		if why := i.RetireBlocker(r.Key); why != "" {
			p.note("retire-send of " + r.Key + " waits: " + why)
		}
		if m, found := i.Removal(r.Key, r.Retire.Phase); found && m.Journal.Pending != nil && m.Journal.Pending.Phase == reconcile.RecoveryRequired {
			if _, applied := deployment.AppliedResult(s, m.Command); applied {
				return state.Refuse("the removal's command is already applied")
			}
		}
		if validStandaloneCleanup(entry) {
			i, err = i.SendAcceptedPolicyRemoval(i.Revision(), r.Key, r.Retire.Phase)
		} else {
			i, err = i.SendRemoval(i.Revision(), c, retirement.Actor, r.Key, r.Retire.Phase)
		}
	case "retire-unknown":
		m, ok := i.Removal(r.Key, r.Retire.Phase)
		if !ok || m.Journal.Pending == nil || m.Journal.Pending.Phase != reconcile.Dispatched {
			return state.Refuse("the removal has no dispatched command pending")
		}
		if _, applied := deployment.AppliedResult(s, m.Command); applied {
			return state.Refuse("the removal's command is already applied")
		}
		i, err = i.UnknownRemoval(i.Revision(), r.Key, r.Retire.Phase)
	case "retire-collect":
		if r.Refused != nil {
			target, ok := retirementTarget(i, r.Key)
			if !ok || !p.reportsFor(s, r.Reporter, []deployment.Step{target.Original.Step}, r.Key) {
				return state.Refuse("a refusal is taken only from the target's owner")
			}
		}
		if m, ok := i.Removal(r.Key, r.Retire.Phase); ok && m.Result == nil {
			// Only the removal's own command writes the object while the
			// phase is open, so an applied command cannot read as refused.
			_, applied := deployment.AppliedResult(s, m.Command)
			if applied && r.Refused != nil {
				return state.Refuse("the removal's command is applied, so it was not refused")
			}
			if !applied && r.Refused == nil {
				return state.Refuse("the removal's command is not applied")
			}
		}
		if r.Refused != nil {
			i, err = i.RefuseRemoval(i.Revision(), r.Key, r.Retire.Phase, s, *r.Refused)
		} else {
			i, err = i.SettleRemoval(i.Revision(), r.Key, r.Retire.Phase, s)
		}
	case "retire-gone":
		superseded := false
		var generation uint64
		for _, target := range retirement.Targets {
			if target.Original.Step.Key == r.Key {
				superseded, generation = target.Superseded, target.Original.Result.Generation
			}
		}
		for _, b := range a.bindings.Live() {
			source, ok := a.BindingSource(b.Digest())
			if !ok || source.Task.Key != r.Key && source.Inputs.Key != r.Key {
				continue
			}
			// A surged original's successor keeps its own live binding;
			// only bindings of the original's generation hold it open.
			if superseded && (source.Task.Key == r.Key && source.Task.Generation != generation || source.Inputs.Key == r.Key && source.Inputs.Generation != generation) {
				continue
			}
			return state.Refuse("a binding source of the task still needs it")
		}
		if superseded {
			i, err = i.SupersededGone(i.Revision(), r.Key, r.Retire.Gone)
		} else {
			i, err = i.Gone(i.Revision(), r.Key, r.Retire.Gone)
		}
		if err == nil {
			a, err = p.closeAppNetwork(s, r, a, entry)
		}
	case "retire-abandoned":
		// The owner left the cluster for good (node remove --force) and a
		// node cleanup let this exact original go: it stands for the Gone
		// the owner can no longer sign. Live bindings still hold it open.
		members, membersErr := p.Members(s)
		if membersErr != nil || !members.WorkKey(r.Reporter) {
			return p.noteAt(state.Forbidden)
		}
		target, ok := retirementTarget(i, r.Key)
		if !ok {
			return state.Refuse("no retirement target for that key")
		}
		cleanup, at, abandoned := p.abandonedBy(s, r.Key, target.Original.Result.Generation)
		if !abandoned || members.WorkKey(cleanup.Key) || members.MemberKey(target.Original.Step.Owner) {
			return state.Refuse("the target is not abandoned by a removed node")
		}
		// The original's input binding lets go with it: its secret uses,
		// volume pins and lifecycle checker are returned without the
		// owner's signature (the leases only; provider values and volume
		// data stay for an explicit adopt).
		for _, b := range a.bindings.Live() {
			source, ok := a.BindingSource(b.Digest())
			if !ok || !(source.Task.Key == r.Key && source.Task.Generation == target.Original.Result.Generation || source.Inputs.Key == r.Key && source.Inputs.Generation == target.Original.Result.Generation) {
				continue
			}
			more, code := p.releaseBindingAbandoned(s, &a, b)
			if code != state.Applied {
				return nil, code
			}
			if extra == nil {
				extra = map[string][]byte{}
			}
			for k, v := range more {
				extra[k] = v
			}
		}
		if target.Original.Step.Retain && target.Original.Step.Kind == "volume" {
			// The data stays with the Volume (only an explicit adopt moves it);
			// the lease the task held was returned above, so none may remain.
			v, e := p.Volumes(s)
			if e != nil {
				return p.noteAt(state.Invalid)
			}
			id := r.Key[strings.LastIndex(r.Key, "/")+1:]
			row, exists := v.entries[r.Tenant+"/"+r.App+"/"+id]
			// A Volume that was never made or is gone leaves no data to keep.
			if exists && len(row.State.Consumers()) != 0 {
				return state.Refuse("the volume still has consumers")
			}
		}
		i, err = i.Abandon(i.Revision(), r.Key, at)
		if err == nil {
			a, err = p.closeAppNetwork(s, r, a, entry)
		}
	case "retire-retain":
		for _, target := range retirement.Targets {
			if target.Original.Step.Key == r.Key && target.Original.Step.Kind == "volume" {
				v, e := p.Volumes(s)
				if e != nil {
					return p.noteAt(state.Invalid)
				}
				id := r.Key[strings.LastIndex(r.Key, "/")+1:]
				row, exists := v.entries[r.Tenant+"/"+r.App+"/"+id]
				if !exists || len(row.State.Consumers()) != 0 || row.Native.Owner.Native != r.Retire.Retained.Native {
					return state.Refuse("the retained volume is gone, still has consumers, or has another native owner")
				}
			}
		}
		i, err = i.Retained(i.Revision(), r.Key, r.Retire.Retained)
	case "retire-finish":
		for _, target := range retirement.Targets {
			if target.Original.Step.Kind == "task" && target.Closed {
				allocations, err := a.NetworkRetirementAllocations(r.Tenant, r.App, target.Original.Step.Key)
				if err != nil || len(allocations) != 0 {
					return state.Refuse("the task still has network allocations")
				}
			}
		}
		for _, b := range a.bindings.Live() {
			if b.Needs().Use.Tenant == r.Tenant && b.Needs().Use.App == r.App && !preserveRetirementBinding(s, a, entry, retirement, b) {
				return state.Refuse("a live binding of the app still needs retiring")
			}
		}
		if entry.Delivery != nil && !retirement.KeepExecution {
			actor := retirement.Actor
			d, finishErr := entry.Delivery.FinishRetirement(entry.Delivery.Revision(), c, actor)
			err = finishErr
			if err == nil {
				entry.Delivery, i = &d, d.Inventory()
			}
		} else {
			i, err = i.FinishRetirement(i.Revision())
		}
	default:
		return p.noteAt(state.Forbidden)
	}
	if err != nil {
		return appRefusal("the retirement refused the report", err)
	}
	if i, err = i.TrimRetiredBackends(); err != nil {
		return appRefusal("the stored observations cannot be trimmed", err)
	}
	entry.Inventory = i
	a.setEntry(appKey(r.Tenant, r.App), entry)
	writes, code := p.appsCheckpoint(s, a, r.At)
	if code != state.Applied || len(extra) == 0 {
		return writes, code
	}
	for k, v := range extra {
		if _, exists := writes[k]; exists {
			return p.noteAt(state.Invalid)
		}
		writes[k] = v
	}
	return writes, state.Applied
}

// releaseBindingAbandoned returns the leases of an original's binding whose
// owner left the cluster for good, and the checkpoints they touch (vault,
// volumes, lifecycle). It removes the binding and its source from a.
func (p Policy) releaseBindingAbandoned(s state.State, a *Apps, b deployment.Binding) (map[string][]byte, state.Code) {
	vault, err := p.Vault(s)
	if err != nil {
		return p.noteAt(state.Invalid)
	}
	registry, err := p.Volumes(s)
	if err != nil {
		return p.noteAt(state.Invalid)
	}
	checkers, err := p.Lifecycles(s)
	if err != nil {
		return p.noteAt(state.Invalid)
	}
	released, err := a.bindings.ReleaseAbandoned(a.bindings.Revision(), b, vault.Approvals, volumeStates(registry))
	if err != nil {
		return appRefusal("the abandoned binding cannot be released", err)
	}
	out := map[string][]byte{}
	merge := func(values map[string][]byte, code state.Code) bool {
		if code != state.Applied {
			return false
		}
		for k, v := range values {
			out[k] = v
		}
		return true
	}
	if use, has := CheckerBindingUse(b); has {
		before := checkers.Revision()
		if checkers, err = checkers.Release(use); err != nil {
			return appRefusal("the checker binding cannot be released", err)
		}
		if checkers.Revision() != before && !merge(p.lifecycleCheckpoint(s, checkers)) {
			return p.noteAt(state.Invalid)
		}
	}
	if released.Approvals.Revision() != vault.Approvals.Revision() {
		vault.Approvals = released.Approvals
		if !merge(p.vaultCheckpoint(s, vault)) {
			return p.noteAt(state.Invalid)
		}
	}
	changed := false
	for key, next := range released.Volumes {
		row := registry.entries[key]
		if row.State.Revision() == next.Revision() {
			continue
		}
		changed = true
		row.State = next
		var grants []volumeGrant
		for _, consumer := range next.Consumers() {
			if i := slices.IndexFunc(row.Grants, func(g volumeGrant) bool { return g.Consumer == consumer }); i >= 0 {
				grants = append(grants, row.Grants[i])
			} else {
				return p.noteAt(state.Invalid)
			}
		}
		row.Grants = grants
		registry.entries[key] = row
	}
	if changed && !merge(p.volumeCheckpoint(s, registry)) {
		return p.noteAt(state.Invalid)
	}
	a.bindings = released.Inventory
	a.sources = slices.DeleteFunc(slices.Clone(a.sources), func(row AppBindingSource) bool { return row.Digest == b.Digest() })
	return out, state.Applied
}

// Partial CD retirement closes only its selected resources. Unchanged Tasks
// retain their original input/Secret/Volume binding; full down cannot do so.
// This is structural provenance, never fresh activation authority.
func preserveRetirementBinding(s state.State, a Apps, entry appEntry, retirement deployment.RetirementView, b deployment.Binding) bool {
	if retirement.Down || entry.Down != nil || !retirement.KeepExecution && (entry.PendingSync == nil || entry.Delivery == nil) {
		return false
	}
	n, scope := b.Needs(), entry.Inventory.Scope()
	if n.Use.Tenant != scope.Tenant || n.Use.App != scope.App || n.Use.Deployment != scope.Deployment {
		return false
	}
	source, known := a.BindingSource(b.Digest())
	if !known || source.Task.Key == "" {
		return false
	}
	for _, ref := range []deployment.ObjectRef{source.Task, source.Inputs} {
		if ref == (deployment.ObjectRef{}) {
			continue
		}
		claim, found := bindingClaim(entry, ref)
		current := s.Object(ref.Key)
		if !found || claim.Removed || claim.Retained || !current.Present || current.Generation != ref.Generation || current.Revision != ref.Revision || current.Value != claim.Command.Value {
			return false
		}
		for _, target := range retirement.Targets {
			// A surged original's successor keeps its own binding.
			if target.Original.Step.Key == ref.Key && !(target.Superseded && ref.Generation != target.Original.Result.Generation) {
				return false
			}
		}
	}
	return true
}
func (p Policy) admitAppRemoval(s state.State, a Apps, cmd state.Command) bool {
	for _, key := range a.pendingRemovalApps(cmd.Key) {
		entry := a.entry(key)
		r, ok := entry.Inventory.Retirement()
		if !ok || !strings.HasPrefix(cmd.Actor, "user/") && !validStandaloneCleanup(entry) || p.authorizeAppRemoval(s, entry) != nil {
			continue
		}
		for _, target := range r.Targets {
			if target.Closed || !entry.Inventory.CanRetire(target.Original.Step.Key) {
				continue
			}
			for _, m := range []*deployment.Mutation{target.Drain, target.Proof, target.Delete} {
				if m != nil && m.Command == cmd && m.Result == nil && m.Journal.Pending != nil && (m.Journal.Pending.Phase == reconcile.Dispatched || m.Journal.Pending.Phase == reconcile.RecoveryRequired) {
					return true
				}
			}
		}
	}
	return false
}
func appRemovalResult(entry appEntry, cmd state.Command) (*state.Result, bool) {
	if r, ok := entry.Inventory.Retirement(); ok {
		for _, t := range r.Targets {
			for _, m := range []*deployment.Mutation{t.Drain, t.Proof, t.Delete} {
				if m != nil && m.Command == cmd {
					return m.Result, true
				}
			}
		}
	}
	for _, claim := range entry.Inventory.Claims() {
		if claim.Removal != nil {
			for _, m := range []*deployment.Mutation{claim.Removal.Drain, claim.Removal.Proof, claim.Removal.Delete} {
				if m != nil && m.Command == cmd {
					return m.Result, true
				}
			}
		}
	}
	return nil, false
}

func isRetirementAction(action string) bool { return strings.HasPrefix(action, "retire-") }
