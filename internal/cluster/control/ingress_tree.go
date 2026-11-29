// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// IngressTreeKey is the ingress mappable/slot tree
// (devel/design/ingress-mappable-slots.md). The book holds only the explicit
// records (points and slots); the tree shape is rebuilt from them by
// tree.Build, deterministically, on every node. Each element is its own
// checkpoint blob, so a change writes only the records it touched.
const IngressTreeKey = "control/ingress-tree"

// Ingress tree actions. Every payload is IngressTreeChange.
//
//   - IngressTreeChangeAction edits records of one scope; Change.Expected is
//     that scope's root revision (Roots[scope], 0 before its first change).
//   - IngressSlotControlAction is enable, switch and disabled-set on one
//     slot, allowed on Auto slots too; Change.Expected is the slot's own
//     revision, so it never conflicts with edits elsewhere in the scope.
//   - IngressACMEAction is acme-reserve and acme-release, done by the web
//     certificate automation as a System actor.
const (
	IngressTreeChangeAction  = "ingress-tree-change"
	IngressSlotControlAction = "ingress-slot-control"
	IngressACMEAction        = "ingress-acme-reserve"
)

// IngressClusterScope is the scope of cluster-owned records.
const IngressClusterScope = "-"

// IngressTreeChange is one signed change: the scope it is written in and
// its ops, applied in order and all or nothing.
type IngressTreeChange struct {
	Scope string
	Slot  string `json:",omitempty"`
	Ops   []tree.Op
}

// IngressTreeLast is the last committed change, kept for its event.
type IngressTreeLast struct {
	Origin   UserOperation
	From, To uint64
	Changed  []string `json:",omitempty"`
	Warnings []string `json:",omitempty"`
}

type ingressTreeCheckpoint struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Roots    map[string]uint64
	Points   map[string]tree.Point
	Slots    map[string]tree.Slot
	Last     *IngressTreeLast `json:",omitempty"`
}

// IngressTreeState is the committed book.
type IngressTreeState struct {
	Revision uint64
	Roots    map[string]uint64
	Tree     tree.Tree
	Last     *IngressTreeLast
}

// IngressTree is the committed tree; empty before its first change.
func (p Policy) IngressTree(s state.State) (IngressTreeState, error) {
	raw, revision, err := readCheckpoint(s, IngressTreeKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return IngressTreeState{}, err
	}
	out := IngressTreeState{Roots: map[string]uint64{}, Tree: tree.Tree{Points: map[string]tree.Point{}, Slots: map[string]tree.Slot{}}}
	if raw == nil {
		return out, nil
	}
	var disk ingressTreeCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision {
		return IngressTreeState{}, ErrCatalog
	}
	if disk.Last != nil && (disk.Last.To > revision || disk.Last.From >= disk.Last.To || disk.Last.Origin.VerifyOriginal(p.Cluster) != nil) {
		return IngressTreeState{}, ErrCatalog
	}
	if disk.Roots != nil {
		out.Roots = disk.Roots
	}
	if disk.Points != nil {
		out.Tree.Points = disk.Points
	}
	if disk.Slots != nil {
		out.Tree.Slots = disk.Slots
	}
	// A stored tree that no longer validates was written by a broken
	// reduction; refuse it rather than serve it.
	if tree.Validate(out.Tree) != nil || checkStoredRoutables(out.Tree) != nil {
		return IngressTreeState{}, ErrCatalog
	}
	out.Revision, out.Last = revision, disk.Last
	return out, nil
}

func (p Policy) writeIngressTree(s state.State, b IngressTreeState) (map[string][]byte, state.Code) {
	raw, err := json.Marshal(ingressTreeCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: b.Revision, Roots: b.Roots, Points: b.Tree.Points, Slots: b.Tree.Slots, Last: b.Last})
	if err != nil || len(raw) > 16<<20 {
		return nil, state.ConditionFailed
	}
	return writeCheckpoint(s, IngressTreeKey, p.Cluster, p.TrustRoot, b.Revision, raw)
}

// ingressScopeOf is the scope a record belongs to: its owner's tenant, or
// the cluster scope.
func ingressScopeOf(o tree.Owner) string {
	if o.Kind == tree.OwnerCluster || o.Tenant == "" {
		return IngressClusterScope
	}
	return o.Tenant
}

// slotControlOps are the ops IngressSlotControlAction carries.
var slotControlOps = map[string]bool{tree.OpEnable: true, tree.OpSwitch: true, tree.OpDisabledSet: true}

var acmeOps = map[string]bool{tree.OpACMEReserve: true, tree.OpACMERelease: true}

// ingressActor is the tree actor of an authorized operation. Authorization
// already ran (authorizeIngressTree), so this only names the role.
func ingressActor(action string, v IngressTreeChange) tree.Actor {
	if v.Scope == IngressClusterScope {
		return tree.Actor{Owner: tree.Owner{Kind: tree.OwnerCluster}, Admin: true, System: action == IngressACMEAction}
	}
	return tree.Actor{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: v.Scope}}
}

// PlanIngressTree runs a change against the committed tree without
// committing it: the result is what ingress-tree-plan shows (records that
// would change, warnings) or the refusal with its INGRESS_* code. The
// session must be allowed to make the change.
func (p Policy) PlanIngressTree(s state.State, session access.Session, at int64, action string, v IngressTreeChange, expected uint64) (tree.Result, uint64, error) {
	current, err := p.Current(s)
	if err != nil {
		return tree.Result{}, 0, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return tree.Result{}, 0, err
	}
	if authorizeIngressChange(current, c, session, at, action, v) != nil {
		return tree.Result{}, 0, access.ErrDenied
	}
	book, err := current.IngressTree(s)
	if err != nil {
		return tree.Result{}, 0, err
	}
	return planIngress(book, action, v, expected)
}

// planIngress checks shape and Expected, then applies the ops at the next
// revision.
func planIngress(book IngressTreeState, action string, v IngressTreeChange, expected uint64) (tree.Result, uint64, error) {
	if len(v.Ops) == 0 || len(v.Ops) > 256 || (v.Scope != IngressClusterScope && !validID(v.Scope)) {
		return tree.Result{}, 0, &tree.Error{Code: tree.CodeInvalid, Why: "empty or oversized change, or bad scope"}
	}
	for _, op := range v.Ops {
		switch action {
		case IngressSlotControlAction:
			if !slotControlOps[op.Op] || op.Slot != v.Slot || v.Slot == "" {
				return tree.Result{}, 0, &tree.Error{Code: tree.CodeOpNotAllowed, At: op.Slot, Why: op.Op + " is not a slot control op"}
			}
		case IngressACMEAction:
			if !acmeOps[op.Op] {
				return tree.Result{}, 0, &tree.Error{Code: tree.CodeOpNotAllowed, At: op.Address, Why: op.Op + " is not an acme op"}
			}
		default:
			if acmeOps[op.Op] {
				return tree.Result{}, 0, &tree.Error{Code: tree.CodeOpNotAllowed, At: op.Address, Why: op.Op + " takes " + IngressACMEAction}
			}
		}
	}
	if action == IngressSlotControlAction {
		slot, ok := book.Tree.Slots[v.Slot]
		if !ok {
			return tree.Result{}, 0, &tree.Error{Code: tree.CodeSlotUnknown, At: v.Slot}
		}
		if slot.Revision != expected || ingressScopeOf(slot.Owner) != v.Scope {
			return tree.Result{}, 0, &tree.Error{Code: tree.CodeStale, At: v.Slot}
		}
	} else if book.Roots[v.Scope] != expected {
		return tree.Result{}, 0, &tree.Error{Code: tree.CodeStale, At: v.Scope}
	}
	next := book.Revision + 1
	r, err := tree.Apply(book.Tree, ingressActor(action, v), v.Ops, next)
	return r, next, err
}

func (p Policy) reduceIngressTree(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind != state.Module || cmd.Key != IngressTreeKey {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	var v IngressTreeChange
	if canonical(op.Change.Payload, &v) != nil {
		return nil, state.Invalid
	}
	// X10: an entry names every feature its change uses (upgrades.md 3-2).
	if need, err := IngressChangeFeatures(v); err != nil || !cmd.Features.HasAll(need) {
		return nil, state.Invalid
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, state.Invalid
	}
	// The FSM re-runs the whole change (Routable Compile included), so a
	// committed tree is valid whatever the writer checked.
	r, next, err := planIngress(book, op.Change.Action, v, op.Change.Expected)
	if err != nil {
		if tree.CodeOf(err) == tree.CodeInvalid {
			return nil, state.Invalid
		}
		return nil, state.ConditionFailed
	}
	roots := maps.Clone(book.Roots)
	for _, id := range r.Changed {
		for _, o := range ingressOwners(book.Tree, r.Tree, id) {
			roots[ingressScopeOf(o)] = next
		}
	}
	return p.writeIngressTree(s, IngressTreeState{Revision: next, Roots: roots, Tree: r.Tree, Last: &IngressTreeLast{Origin: op, From: book.Revision, To: next, Changed: r.Changed, Warnings: r.Warnings}})
}

// ingressOwners are the owners of record id before and after a change: a
// record that moved scope (delegate) bumps both roots.
func ingressOwners(before, after tree.Tree, id string) []tree.Owner {
	var out []tree.Owner
	for _, t := range []tree.Tree{before, after} {
		if pt, ok := t.Points[id]; ok {
			out = append(out, pt.Owner)
		}
		if sl, ok := t.Slots[id]; ok {
			out = append(out, sl.Owner)
		}
	}
	return out
}

// authorizeIngressTree: the cluster scope takes a cluster manager; a tenant
// scope takes route management on that tenant. The ACME action is cluster
// scope only.
func authorizeIngressTree(p Policy, _ state.State, c access.Catalog, op UserOperation) error {
	var v IngressTreeChange
	if canonical(op.Change.Payload, &v) != nil {
		return access.ErrInvalid
	}
	return authorizeIngressChange(p, c, op.Session, op.At, op.Change.Action, v)
}

func authorizeIngressChange(p Policy, c access.Catalog, session access.Session, at int64, action string, v IngressTreeChange) error {
	issuer := p.Issuer(session.Issuer)
	if v.Scope == IngressClusterScope {
		return c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "")
	}
	if action == IngressACMEAction || !validID(v.Scope) {
		return access.ErrDenied
	}
	return c.AuthorizeSession(session, p.Cluster, issuer, at, v.Scope, access.ManageRoutes, "")
}

// ingressTreeTenantGone drops the records owned by tenants c no longer
// holds. Cluster points a gone tenant asked for (Pending) go too.
func ingressTreeTenantGone(p Policy, s state.State, c access.Catalog) (map[string][]byte, state.Code) {
	if s.Object(IngressTreeKey).Revision == 0 {
		return nil, state.Applied
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, state.Invalid
	}
	gone := func(o tree.Owner) bool {
		if o.Tenant == "" {
			return false
		}
		row, ok := c.Tenant(o.Tenant)
		return !ok || row.Phase == access.TenantDeleted
	}
	t, dropped := book.Tree.Clone(), false
	roots := maps.Clone(book.Roots)
	for id, pt := range t.Points {
		if gone(pt.Owner) {
			delete(t.Points, id)
			delete(roots, pt.Owner.Tenant)
			dropped = true
		}
	}
	for id, sl := range t.Slots {
		if gone(sl.Owner) {
			delete(t.Slots, id)
			delete(roots, sl.Owner.Tenant)
			dropped = true
		}
	}
	if !dropped {
		return nil, state.Applied
	}
	// A cleanup is no user's change; Last stays, so no event is emitted.
	return p.writeIngressTree(s, IngressTreeState{Revision: book.Revision + 1, Roots: roots, Tree: t, Last: book.Last})
}

// ingressTreeBook is the IngressTreeKey Raft book (see book.go).
var ingressTreeBook = Book{
	Key:        IngressTreeKey,
	Actions:    []string{IngressTreeChangeAction, IngressSlotControlAction, IngressACMEAction},
	Reduce:     Policy.reduceIngressTree,
	Authorize:  authorizeIngressTree,
	Events:     rootEvents(ingressTreeEvents),
	TenantGone: ingressTreeTenantGone,
}

func ingressTreeEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, err := p.IngressTree(before)
	if err != nil {
		return err
	}
	next, err := p.IngressTree(after)
	if err != nil || next.Revision == old.Revision || next.Last == nil || next.Last.To != next.Revision {
		return err
	}
	last := next.Last
	var v IngressTreeChange
	_ = canonical(last.Origin.Change.Payload, &v)
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To}
	eventReason(&detail, last.Origin)
	detail.OperatorReason, detail.Reason = detail.Reason, IngressTreeSummary(v)
	scope := v.Scope
	if scope == IngressClusterScope {
		scope = "cluster"
	}
	emit("ingress-tree-changed", scope, eventlog.Target{Tenant: strings.TrimPrefix(v.Scope, IngressClusterScope)}, detail)
	return nil
}

// IngressTreeSummary is a change in one line for events and logs.
func IngressTreeSummary(v IngressTreeChange) string {
	parts := make([]string, 0, len(v.Ops))
	for _, op := range v.Ops {
		at := op.Address
		if at == "" {
			at = op.Slot
		}
		parts = append(parts, op.Op+" "+at)
	}
	return strings.Join(parts, "; ")
}

// IngressTreeView is the tree a session may read: every record for a
// cluster manager, the tenant's own records (and the cluster domains it
// hangs under, without their slots) otherwise.
type IngressTreeView struct {
	Schema   uint8
	Revision uint64
	Roots    map[string]uint64
	Tree     tree.Tree
}

// ReadIngressTree is the tree for scope ("-" or a tenant).
func (p Policy) ReadIngressTree(s state.State, session access.Session, at int64, scope string) (IngressTreeView, error) {
	current, err := p.Current(s)
	if err != nil {
		return IngressTreeView{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return IngressTreeView{}, err
	}
	issuer := current.Issuer(session.Issuer)
	admin := c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") == nil
	if scope == IngressClusterScope && !admin {
		return IngressTreeView{}, access.ErrDenied
	}
	if scope != IngressClusterScope && (!validID(scope) || (!admin && c.AuthorizeSession(session, p.Cluster, issuer, at, scope, access.Read, "") != nil)) {
		return IngressTreeView{}, access.ErrDenied
	}
	book, err := current.IngressTree(s)
	if err != nil {
		return IngressTreeView{}, err
	}
	out := IngressTreeView{Schema: 1, Revision: book.Revision, Roots: map[string]uint64{}, Tree: tree.Tree{Points: map[string]tree.Point{}, Slots: map[string]tree.Slot{}}}
	if scope == IngressClusterScope {
		out.Roots, out.Tree = book.Roots, book.Tree
		return out, nil
	}
	out.Roots[scope] = book.Roots[scope]
	for id, pt := range book.Tree.Points {
		if pt.Owner.Tenant == scope || pt.Domain && ingressDomainHolds(book.Tree, pt, scope) {
			out.Tree.Points[id] = pt
		}
	}
	for id, sl := range book.Tree.Slots {
		if sl.Owner.Tenant == scope {
			out.Tree.Slots[id] = sl
		}
	}
	return out, nil
}

// ingressDomainHolds reports whether tenant has a record under domain point d.
func ingressDomainHolds(t tree.Tree, d tree.Point, tenant string) bool {
	under := func(a tree.Address) bool {
		return a.Host == d.Address.Host || strings.HasSuffix(a.Host, "."+d.Address.Host)
	}
	for _, pt := range t.Points {
		if pt.Owner.Tenant == tenant && under(pt.Address) {
			return true
		}
	}
	for _, sl := range t.Slots {
		if sl.Owner.Tenant == tenant && under(sl.Address) {
			return true
		}
	}
	return false
}

// IngressTreeCode is the INGRESS_* code of a refused plan, "" otherwise.
func IngressTreeCode(err error) string {
	var e *tree.Error
	if errors.As(err, &e) {
		return string(e.Code)
	}
	return ""
}
