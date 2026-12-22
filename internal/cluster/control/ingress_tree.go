// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/permit"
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
	// Origin is the signed change; zero for an Auto sync (Auto is set) and
	// a routable advance (Advance is set).
	Origin   UserOperation
	Auto     *IngressTreeAuto         `json:",omitempty"`
	Advance  []IngressRoutableAdvance `json:",omitempty"`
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
	// AutoStatus is the last Auto sync of each app ("tenant/app").
	AutoStatus map[string]IngressTreeAutoStatus `json:",omitempty"`
}

// IngressTreeState is the committed book.
type IngressTreeState struct {
	Revision uint64
	Roots    map[string]uint64
	Tree     tree.Tree
	Last     *IngressTreeLast
	// AutoStatus is the last Auto sync of each app ("tenant/app").
	AutoStatus map[string]IngressTreeAutoStatus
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
	if disk.Last != nil && (disk.Last.To > revision || disk.Last.From >= disk.Last.To || !disk.Last.oneOrigin(p.Cluster)) {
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
	for key, st := range disk.AutoStatus {
		tenant, app, ok := strings.Cut(key, "/")
		if !ok || !validID(tenant) || !validID(app) || st.AppRevision == 0 || st.Revision > revision || (st.Code == "") == (st.Revision == 0) {
			return IngressTreeState{}, ErrCatalog
		}
	}
	out.Revision, out.Last, out.AutoStatus = revision, disk.Last, disk.AutoStatus
	return out, nil
}

// oneOrigin: a change has exactly one of a signed operation, an Auto sync
// and a routable advance.
func (l IngressTreeLast) oneOrigin(cluster [32]byte) bool {
	n := 0
	if l.Auto != nil {
		n++
	}
	if len(l.Advance) != 0 {
		n++
	}
	if l.Origin.VerifyOriginal(cluster) == nil {
		n++
	}
	return n == 1
}

func (p Policy) writeIngressTree(s state.State, b IngressTreeState) (map[string][]byte, state.Code) {
	raw, err := json.Marshal(ingressTreeCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: b.Revision, Roots: b.Roots, Points: b.Tree.Points, Slots: b.Tree.Slots, Last: b.Last, AutoStatus: b.AutoStatus})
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
// It refuses ops at or under /.seafield and stamps a new domain's
// generation (tree.Point.Since): both 0.1.0 baseline.
func ingressActor(action string, v IngressTreeChange, user string, at int64, env IngressEnv) tree.Actor {
	const reserve, stamp = true, true
	if v.Scope == IngressClusterScope {
		return tree.Actor{Owner: tree.Owner{Kind: tree.OwnerCluster}, Admin: true, System: action == IngressACMEAction, User: user, At: at, ReserveSeafield: reserve, StampSince: stamp, Ports: env.Ports, VPN: env.VPN, Note: env.Note}
	}
	return tree.Actor{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: v.Scope}, User: user, At: at, ReserveSeafield: reserve, StampSince: stamp, Ports: env.Ports, VPN: env.VPN, Note: env.Note}
}

// IngressEnv is what a tree change reads besides the tree: the port permit
// book (tcp and udp seats are admitted by it) and a sink for the detail of a
// refusal the committed text leaves out. The zero value grants no port.
type IngressEnv struct {
	Ports tree.PortGrants
	// VPN is the virtual apps book (ingress/vpn seats are admitted by it).
	VPN  tree.VPNEntrances
	Note func(string)
}

// lazyPortGrants reads the port permit book only when a change asks for it:
// almost every tree change names no tcp or udp seat.
type lazyPortGrants struct {
	read func() (permit.PortBook, error)
	book *permit.PortBook
	err  error
}

func (l *lazyPortGrants) load() (permit.PortBook, bool) {
	if l.book == nil && l.err == nil {
		b, err := l.read()
		if err != nil {
			l.err = err
		} else {
			l.book = &b
		}
	}
	if l.err != nil {
		return permit.PortBook{}, false
	}
	return *l.book, true
}

func (l *lazyPortGrants) Allows(tenant, node string, port uint16) bool {
	b, ok := l.load()
	return ok && b.Allows(tenant, node, port)
}

func (l *lazyPortGrants) Checked(tenant, node string) string {
	b, ok := l.load()
	if !ok {
		return "the port permit book does not read: " + l.err.Error()
	}
	return b.Checked(tenant, node)
}

// lazyVPNEntrances reads the virtual apps book only when a change sets an
// ingress/vpn seat.
type lazyVPNEntrances struct {
	read func() (VirtualApps, error)
	book *VirtualApps
	err  error
}

// Entrance answers VPNNoApp when the book does not read: a seat is never
// admitted on a guess.
func (l *lazyVPNEntrances) Entrance(tenant, app, node string) tree.VPNEntrance {
	if l.book == nil && l.err == nil {
		b, err := l.read()
		if err != nil {
			l.err = err
		} else {
			l.book = &b
		}
	}
	if l.err != nil {
		return tree.VPNNoApp
	}
	return vpnBook{*l.book}.Entrance(tenant, app, node)
}

// vpnBook is a read virtual apps book as tree.VPNEntrances.
type vpnBook struct{ b VirtualApps }

// Entrance implements tree.VPNEntrances.
func (v vpnBook) Entrance(tenant, app, node string) tree.VPNEntrance {
	a, ok := v.b.Lookup(tenant, app)
	if !ok {
		return tree.VPNNoApp
	}
	if !slices.Contains(a.Gateways, node) {
		return tree.VPNNotEntrance
	}
	return tree.VPNEntranceOK
}

// VPNEntrances reads the committed virtual apps book as the entrances of
// the VPN seats (the node side re-checks it each time it serves seats).
func (p Policy) VPNEntrances(s state.State) (tree.VPNEntrances, error) {
	b, err := p.VirtualApps(s)
	if err != nil {
		return nil, err
	}
	return vpnBook{b}, nil
}

// ingressEnv is the env of a change on state s; note records why a refusal
// happened (Policy.note) so the explain text can say it.
func (p Policy) ingressEnv(s state.State) IngressEnv {
	return IngressEnv{Ports: &lazyPortGrants{read: func() (permit.PortBook, error) { return p.PortPermits(s) }},
		VPN: &lazyVPNEntrances{read: func() (VirtualApps, error) { return p.VirtualApps(s) }}, Note: p.note}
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
	// A writer always refuses /.seafield, as the FSM does.
	r, next, err := planIngress(book, action, v, expected, session.User, at, current.ingressEnv(s))
	if err == nil {
		err = current.checkRegistryPlaces(s, r.Tree, r.Changed)
	}
	return r, next, err
}

// planIngress checks shape and Expected, then applies the ops at the next
// revision.
func planIngress(book IngressTreeState, action string, v IngressTreeChange, expected uint64, user string, at int64, env IngressEnv) (tree.Result, uint64, error) {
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
	r, err := tree.Apply(book.Tree, ingressActor(action, v, user, at, env), v.Ops, next)
	return r, next, err
}

func (p Policy) reduceIngressTree(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if isIngressRoutableAdvance(cmd) && cmd.Key == IngressTreeKey {
		return p.reduceIngressRoutableAdvance(s, cmd)
	}
	if cmd.Kind == state.ModuleReport && cmd.Key == IngressTreeKey {
		return p.reduceIngressTreeAuto(s, cmd)
	}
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
	if op.Change.Action == AdoptDomainAction {
		book, err := p.IngressTree(s)
		if err != nil {
			return nil, state.Invalid
		}
		return p.adoptDomain(s, users, op, book)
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
	after, err := ApplyIngressBook(book, op.Change.Action, v, op.Change.Expected, op.Session.User, op.At, p.ingressEnv(s))
	if err == nil {
		err = p.checkRegistryPlaces(s, after.Tree, after.Last.Changed)
	}
	if err != nil {
		p.note("the ingress change is refused: " + err.Error())
		if tree.CodeOf(err) == tree.CodePortNotPermitted {
			// The committed text is fixed and names no grant of anyone: the
			// tenant, node, port and the grants checked are in the note.
			return state.RefuseCode(string(tree.CodePortNotPermitted), "ingress: no port grant covers this seat")
		}
		if tree.CodeOf(err) == tree.CodeVPNNotPermitted {
			// The text is one of tree.VPNText*: fixed, naming no value; the
			// tenant, app and node are in the note.
			var te *tree.Error
			if errors.As(err, &te) {
				return state.RefuseCode(string(tree.CodeVPNNotPermitted), te.Why)
			}
		}
		if tree.CodeOf(err) == tree.CodeInvalid {
			return nil, state.Invalid
		}
		return nil, state.ConditionFailed
	}
	after.Last.Origin = op
	return p.writeIngressTree(s, after)
}

// ApplyIngressBook is the committed book after one change (Last without
// its Origin): the reduction's body, shared with the web fake. It
// refuses ops at or under /.seafield and stamps new domains' generations
// (ingressActor).
func ApplyIngressBook(book IngressTreeState, action string, v IngressTreeChange, expected uint64, user string, at int64, env IngressEnv) (IngressTreeState, error) {
	r, next, err := planIngress(book, action, v, expected, user, at, env)
	if err != nil {
		return IngressTreeState{}, err
	}
	roots := maps.Clone(book.Roots)
	if roots == nil {
		roots = map[string]uint64{}
	}
	for _, id := range r.Changed {
		for _, o := range ingressOwners(book.Tree, r.Tree, id) {
			roots[ingressScopeOf(o)] = next
		}
	}
	return IngressTreeState{Revision: next, Roots: roots, Tree: r.Tree, Last: &IngressTreeLast{From: book.Revision, To: next, Changed: r.Changed, Warnings: r.Warnings}, AutoStatus: book.AutoStatus}, nil
}

// PlanIngressBook is the plan of one change against a book already read
// (the web fake's ingress-tree-plan).
func PlanIngressBook(book IngressTreeState, action string, v IngressTreeChange, expected uint64, user string, at int64, env IngressEnv) (tree.Result, uint64, error) {
	return planIngress(book, action, v, expected, user, at, env)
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
	if op.Change.Action == AdoptDomainAction {
		// An export's re-registration is the system administrator's.
		return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "")
	}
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
	statuses := maps.Clone(book.AutoStatus)
	for key := range statuses {
		tenant, _, _ := strings.Cut(key, "/")
		if gone(tree.Owner{Kind: tree.OwnerTenant, Tenant: tenant}) {
			delete(statuses, key)
			dropped = true
		}
	}
	if !dropped {
		return nil, state.Applied
	}
	// A cleanup is no user's change; Last stays, so no event is emitted.
	return p.writeIngressTree(s, IngressTreeState{Revision: book.Revision + 1, Roots: roots, Tree: t, Last: book.Last, AutoStatus: statuses})
}

// ingressTreeBook is the IngressTreeKey Raft book (see book.go).
var ingressTreeBook = Book{
	Key:       IngressTreeKey,
	Actions:   []string{IngressTreeChangeAction, IngressSlotControlAction, IngressACMEAction, AdoptDomainAction},
	Reduce:    Policy.reduceIngressTree,
	Authorize: authorizeIngressTree,
	AdmitReport: func(p Policy, s state.State, cmd state.Command) error {
		if isIngressRoutableAdvance(cmd) {
			_, err := p.ingressAdvanceReport(s, cmd)
			return err
		}
		_, err := p.ingressAutoReport(s, cmd)
		return err
	},
	ReportOnly: true,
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
	if len(last.Advance) != 0 {
		detail := eventlog.Detail{FromVersion: last.From, ToVersion: last.To, Reason: ingressAdvanceSummary(next.Tree, last.Advance)}
		emit("ingress-tree-changed", "cluster", eventlog.Target{}, detail)
		return nil
	}
	if last.Auto != nil {
		detail := eventlog.Detail{FromVersion: last.From, ToVersion: last.To, Reason: "auto " + last.Auto.App}
		emit("ingress-tree-changed", "app", eventlog.Target{Tenant: last.Auto.Tenant, App: last.Auto.App}, detail)
		return nil
	}
	var v IngressTreeChange
	_ = canonical(last.Origin.Change.Payload, &v)
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To}
	eventReason(&detail, last.Origin)
	detail.OperatorReason, detail.Reason = detail.Reason, IngressTreeSummary(v)
	scope, tenant := "tenant", v.Scope
	if v.Scope == IngressClusterScope {
		scope, tenant = "cluster", ""
	}
	emit("ingress-tree-changed", scope, eventlog.Target{Tenant: tenant}, detail)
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
	// AutoStatus is the last Auto sync of each app of the scope
	// ("tenant/app"): a Code is why its x-sfc.ingress lines are not in
	// the tree (such as INGRESS_DOMAIN_UNKNOWN).
	AutoStatus map[string]IngressTreeAutoStatus `json:",omitempty"`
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
	return IngressTreeViewOf(book, scope), nil
}

// IngressTreeViewOf is the part of book that scope reads (the session's
// right to read it already checked).
func IngressTreeViewOf(book IngressTreeState, scope string) IngressTreeView {
	out := IngressTreeView{Schema: 1, Revision: book.Revision, Roots: map[string]uint64{}, Tree: tree.Tree{Points: map[string]tree.Point{}, Slots: map[string]tree.Slot{}}}
	if scope == IngressClusterScope {
		out.Roots, out.Tree, out.AutoStatus = book.Roots, book.Tree, book.AutoStatus
		return out
	}
	for key, st := range book.AutoStatus {
		if strings.HasPrefix(key, scope+"/") {
			if out.AutoStatus == nil {
				out.AutoStatus = map[string]IngressTreeAutoStatus{}
			}
			out.AutoStatus[key] = st
		}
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
	return out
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

// ExplainIngressTree replays an ingress tree change on the local view and
// names why it is refused, with the detail the committed text leaves out (a
// port refusal names the tenant, node, port and the grants checked). It
// decides nothing: the committed result is the cluster's.
func (p Policy) ExplainIngressTree(s state.State, cmd state.Command) string {
	var why string
	q := p
	q.why = &why
	writes, code := q.reduceIngressTree(s, cmd)
	switch {
	case code == state.Applied:
		return "the change applies on this server's view now"
	case why != "":
		return fmt.Sprintf("code=%d %s", code, why)
	case code == state.NotMet:
		return fmt.Sprintf("code=%d %s", code, string(writes[""]))
	}
	return fmt.Sprintf("code=%d (no reason from the reducer)", code)
}

// VPNEntrancesOf is a read virtual apps book as the entrances of VPN seats.
func VPNEntrancesOf(b VirtualApps) tree.VPNEntrances { return vpnBook{b} }
