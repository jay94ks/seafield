// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// RootGrantsKey is which tenants a system administrator lets run root-mode
// containers on which server (devel/design/root-containers.md). A grant
// only narrows the server's own node.yaml containers.root: without that,
// nothing here lets a root container run there.
const RootGrantsKey = "control/root-grants"

// RootGrantAction changes the grants: payload RootGrantDelta,
// Change.Expected the revision it was read at.
const RootGrantAction = "set-root-grant"

const (
	maxRootGrantNodes   = 1024
	maxRootGrantTenants = 256
)

// RootGrant is one server and the tenants granted root mode there, sorted.
type RootGrant struct {
	Node    string
	Tenants []string
}

// RootGrantBook is the committed grants, sorted by server.
type RootGrantBook struct {
	Revision uint64
	Grants   []RootGrant
}

// RootGrantDelta adds and removes (server, tenant) pairs. A pair already
// there (or already gone) is refused, so a change says exactly what it
// changes.
type RootGrantDelta struct {
	Grant  []RootGrant `json:",omitempty"`
	Revoke []RootGrant `json:",omitempty"`
}

// RootGrantChange is the last committed change, kept for its event.
type RootGrantChange struct {
	Origin   UserOperation
	From, To uint64
	// TenantGone marks the removal of a tenant name's grants when the name
	// is taken again; it is no user's change and has no Origin.
	TenantGone bool `json:",omitempty"`
}

type rootGrantCheckpoint struct {
	Schema  uint8
	Cluster [32]byte
	Book    RootGrantBook
	Last    RootGrantChange
}

// Allows reports whether tenant may run root-mode containers on node, as
// far as the cluster is concerned. The server's node.yaml still decides.
func (b RootGrantBook) Allows(node, tenant string) bool {
	i, ok := slices.BinarySearchFunc(b.Grants, node, func(g RootGrant, n string) int { return compareStrings(g.Node, n) })
	return ok && slices.Contains(b.Grants[i].Tenants, tenant)
}

// Tenants is the tenants granted on node, sorted.
func (b RootGrantBook) Tenants(node string) []string {
	i, ok := slices.BinarySearchFunc(b.Grants, node, func(g RootGrant, n string) int { return compareStrings(g.Node, n) })
	if !ok {
		return nil
	}
	return slices.Clone(b.Grants[i].Tenants)
}

func validRootTenants(tenants []string) bool {
	if len(tenants) == 0 || len(tenants) > maxRootGrantTenants || !slices.IsSorted(tenants) || len(slices.Compact(slices.Clone(tenants))) != len(tenants) {
		return false
	}
	for _, t := range tenants {
		if !lifecycle.ValidID(t) {
			return false
		}
	}
	return true
}

// Valid checks the book's shape.
func (b RootGrantBook) Valid() bool {
	if len(b.Grants) > maxRootGrantNodes {
		return false
	}
	for i, g := range b.Grants {
		if !lifecycle.ValidID(g.Node) || i > 0 && b.Grants[i-1].Node >= g.Node || !validRootTenants(g.Tenants) {
			return false
		}
	}
	return true
}

var errRootGrantDelta = errors.New("root grant change does not apply")

// Apply returns the book after d, at revision+1. expected must be the
// current revision.
func (b RootGrantBook) Apply(expected uint64, d RootGrantDelta) (RootGrantBook, error) {
	if expected != b.Revision || len(d.Grant)+len(d.Revoke) == 0 {
		return b, errRootGrantDelta
	}
	pairs := map[string][]string{}
	for _, g := range b.Grants {
		pairs[g.Node] = slices.Clone(g.Tenants)
	}
	for _, g := range d.Revoke {
		if !lifecycle.ValidID(g.Node) || !validRootTenants(g.Tenants) {
			return b, errRootGrantDelta
		}
		for _, t := range g.Tenants {
			i := slices.Index(pairs[g.Node], t)
			if i < 0 {
				return b, errRootGrantDelta
			}
			pairs[g.Node] = slices.Delete(pairs[g.Node], i, i+1)
		}
	}
	for _, g := range d.Grant {
		if !lifecycle.ValidID(g.Node) || !validRootTenants(g.Tenants) {
			return b, errRootGrantDelta
		}
		for _, t := range g.Tenants {
			if slices.Contains(pairs[g.Node], t) {
				return b, errRootGrantDelta
			}
			pairs[g.Node] = append(pairs[g.Node], t)
		}
	}
	next := RootGrantBook{Revision: b.Revision + 1, Grants: []RootGrant{}}
	for node, tenants := range pairs {
		if len(tenants) == 0 {
			continue
		}
		slices.Sort(tenants)
		next.Grants = append(next.Grants, RootGrant{Node: node, Tenants: tenants})
	}
	slices.SortFunc(next.Grants, func(a, b RootGrant) int { return compareStrings(a.Node, b.Node) })
	if !next.Valid() {
		return b, errRootGrantDelta
	}
	return next, nil
}

// RootGrants is the committed grants; empty before the first change.
func (p Policy) RootGrants(s state.State) (RootGrantBook, error) {
	b, _, err := p.rootGrants(s)
	return b, err
}

func (p Policy) rootGrants(s state.State) (RootGrantBook, RootGrantChange, error) {
	raw, revision, err := readCheckpoint(s, RootGrantsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return RootGrantBook{}, RootGrantChange{}, err
	}
	if raw == nil {
		return RootGrantBook{Grants: []RootGrant{}}, RootGrantChange{}, nil
	}
	var disk rootGrantCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || !disk.Book.Valid() || disk.Book.Revision != revision || disk.Last.To != revision || disk.Last.From+1 != revision || !disk.Last.TenantGone && (disk.Last.Origin.VerifyOriginal(p.Cluster) != nil || disk.Last.Origin.Change.Action != RootGrantAction || disk.Last.Origin.Change.Expected != disk.Last.From) {
		return RootGrantBook{}, RootGrantChange{}, ErrCatalog
	}
	if disk.Book.Grants == nil {
		disk.Book.Grants = []RootGrant{}
	}
	return disk.Book, disk.Last, nil
}

func (p Policy) reduceRootGrant(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind != state.Module || cmd.Key != RootGrantsKey {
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
	if err != nil || op.Change.Action != RootGrantAction || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	var d RootGrantDelta
	if canonical(op.Change.Payload, &d) != nil {
		return nil, state.Invalid
	}
	for _, g := range d.Grant {
		for _, t := range g.Tenants {
			if _, ok := users.Tenant(t); !ok {
				return state.Refuse("a listed tenant does not exist")
			}
		}
	}
	current, _, err := p.rootGrants(s)
	if err != nil {
		return nil, state.Invalid
	}
	if op.Change.Expected != current.Revision {
		return nil, state.ConditionFailed
	}
	next, err := current.Apply(op.Change.Expected, d)
	if err != nil {
		return refuseErr("the root grants cannot change", err)
	}
	raw, err := json.Marshal(rootGrantCheckpoint{Schema: 1, Cluster: p.Cluster, Book: next, Last: RootGrantChange{Origin: op, From: current.Revision, To: next.Revision}})
	if err != nil || len(raw) > 1<<20 {
		return state.Refuse("the root grants are too large")
	}
	return writeCheckpoint(s, RootGrantsKey, p.Cluster, p.TrustRoot, next.Revision, raw)
}

// rootGrantsBook is the RootGrantsKey Raft book (see book.go). Granting is
// for a system administrator who manages the cluster.
var rootGrantsBook = Book{
	Key:       RootGrantsKey,
	Actions:   []string{RootGrantAction},
	Reduce:    Policy.reduceRootGrant,
	Authorize: authorizeSystemCluster,
	Events:    rootEvents(rootGrantEvents),
}

func rootGrantEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, _, err := p.rootGrants(before)
	if err != nil {
		return err
	}
	next, last, err := p.rootGrants(after)
	if err != nil || next.Revision == old.Revision || last.TenantGone {
		return err
	}
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To}
	eventReason(&detail, last.Origin)
	emit("root-grants-changed", "cluster", eventlog.Target{}, detail)
	return nil
}

// RootGrantQuery is the grants read; it takes nothing.
type RootGrantQuery struct{}

// RootGrantView is the committed grants a session may see: all of them
// for a system administrator, else only its own tenants'.
type RootGrantView struct {
	Schema uint8
	Book   RootGrantBook
}

func (v RootGrantView) Valid() bool { return v.Schema == 1 && v.Book.Valid() }

// ReadRootGrants is the grants session may see.
func (p Policy) ReadRootGrants(s state.State, session access.Session, at int64) (RootGrantView, error) {
	current, err := p.Current(s)
	if err != nil {
		return RootGrantView{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return RootGrantView{}, err
	}
	issuer := current.Issuer(session.Issuer)
	if c.VerifySession(session, p.Cluster, issuer, at) != nil {
		return RootGrantView{}, access.ErrDenied
	}
	b, err := current.RootGrants(s)
	if err != nil {
		return RootGrantView{}, err
	}
	if c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") == nil && c.SystemAllowed(session.User) {
		return RootGrantView{Schema: 1, Book: b}, nil
	}
	seen := RootGrantBook{Revision: b.Revision, Grants: []RootGrant{}}
	for _, g := range b.Grants {
		var tenants []string
		for _, t := range g.Tenants {
			if c.AuthorizeSession(session, p.Cluster, issuer, at, t, access.Read, "") == nil {
				tenants = append(tenants, t)
			}
		}
		if len(tenants) > 0 {
			seen.Grants = append(seen.Grants, RootGrant{Node: g.Node, Tenants: tenants})
		}
	}
	return RootGrantView{Schema: 1, Book: seen}, nil
}
