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

// DiagnosticsReadKey is who may read which server's diagnostic records
// (devel/design/diagnostics.md "읽기 권한", Jay 2026-11-29 00:06 KST): the
// sfcd log ring, refusal records, inspect topics and the diagnostics bundle.
// Only the grants live in Raft; the records themselves never do. A system
// administrator needs a grant too.
const DiagnosticsReadKey = "control/diagnostics-read"

// DiagnosticsReadAction changes the grants: payload DiagnosticsReadDelta,
// Change.Expected the revision it was read at.
const DiagnosticsReadAction = "set-diagnostics-read"

// DiagnosticsAllNodes in a grant's Nodes stands for every server, also
// ones added later.
const DiagnosticsAllNodes = "*"

const (
	maxDiagnosticsReaders = 256
	maxDiagnosticsNodes   = 256
)

// DiagnosticsReadGrant is one account and the servers it may read, sorted.
type DiagnosticsReadGrant struct {
	User  string
	Nodes []string
}

// DiagnosticsReadBook is the committed grants, sorted by user.
type DiagnosticsReadBook struct {
	Revision uint64
	Grants   []DiagnosticsReadGrant
	// Adopted are the grants that came from an export (OldID is the
	// account).
	Adopted []settingProvenance `json:",omitempty"`
}

// DiagnosticsReadDelta adds and removes (user, server) pairs. A pair
// already there (or already gone) is refused, so a change says exactly
// what it changes.
type DiagnosticsReadDelta struct {
	Grant  []DiagnosticsReadGrant `json:",omitempty"`
	Revoke []DiagnosticsReadGrant `json:",omitempty"`
}

// DiagnosticsReadChange is the last committed change, kept for its event.
type DiagnosticsReadChange struct {
	Origin   UserOperation
	From, To uint64
}

type diagnosticsReadCheckpoint struct {
	Schema  uint8
	Cluster [32]byte
	Book    DiagnosticsReadBook
	Last    DiagnosticsReadChange
}

// Allows reports whether user may read node's diagnostics.
func (b DiagnosticsReadBook) Allows(user, node string) bool {
	i, ok := slices.BinarySearchFunc(b.Grants, user, func(g DiagnosticsReadGrant, u string) int {
		return compareStrings(g.User, u)
	})
	if !ok {
		return false
	}
	nodes := b.Grants[i].Nodes
	return slices.Contains(nodes, DiagnosticsAllNodes) || slices.Contains(nodes, node)
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func validDiagnosticsNodes(nodes []string) bool {
	if len(nodes) == 0 || len(nodes) > maxDiagnosticsNodes || !slices.IsSorted(nodes) || len(slices.Compact(slices.Clone(nodes))) != len(nodes) {
		return false
	}
	for _, n := range nodes {
		if n != DiagnosticsAllNodes && !lifecycle.ValidID(n) {
			return false
		}
	}
	return true
}

// Valid checks the book's shape.
func (b DiagnosticsReadBook) Valid() bool {
	if len(b.Grants) > maxDiagnosticsReaders {
		return false
	}
	for i, g := range b.Grants {
		if !lifecycle.ValidID(g.User) || i > 0 && b.Grants[i-1].User >= g.User || !validDiagnosticsNodes(g.Nodes) {
			return false
		}
	}
	return true
}

var errDiagnosticsDelta = errors.New("diagnostics read change does not apply")

// Apply returns the book after d, at revision+1. expected must be the
// current revision.
func (b DiagnosticsReadBook) Apply(expected uint64, d DiagnosticsReadDelta) (DiagnosticsReadBook, error) {
	if expected != b.Revision || len(d.Grant)+len(d.Revoke) == 0 {
		return b, errDiagnosticsDelta
	}
	pairs := map[string][]string{}
	for _, g := range b.Grants {
		pairs[g.User] = slices.Clone(g.Nodes)
	}
	for _, g := range d.Revoke {
		if !lifecycle.ValidID(g.User) || !validDiagnosticsNodes(g.Nodes) {
			return b, errDiagnosticsDelta
		}
		for _, n := range g.Nodes {
			i := slices.Index(pairs[g.User], n)
			if i < 0 {
				return b, errDiagnosticsDelta
			}
			pairs[g.User] = slices.Delete(pairs[g.User], i, i+1)
		}
	}
	for _, g := range d.Grant {
		if !lifecycle.ValidID(g.User) || !validDiagnosticsNodes(g.Nodes) {
			return b, errDiagnosticsDelta
		}
		for _, n := range g.Nodes {
			if slices.Contains(pairs[g.User], n) {
				return b, errDiagnosticsDelta
			}
			pairs[g.User] = append(pairs[g.User], n)
		}
	}
	next := DiagnosticsReadBook{Revision: b.Revision + 1, Grants: []DiagnosticsReadGrant{}}
	for _, r := range b.Adopted {
		// A grant that is revoked entirely is no longer the adopted one.
		if len(pairs[r.Target]) != 0 {
			next.Adopted = append(next.Adopted, r)
		}
	}
	for user, nodes := range pairs {
		if len(nodes) == 0 {
			continue
		}
		slices.Sort(nodes)
		next.Grants = append(next.Grants, DiagnosticsReadGrant{User: user, Nodes: nodes})
	}
	slices.SortFunc(next.Grants, func(a, b DiagnosticsReadGrant) int { return compareStrings(a.User, b.User) })
	if !next.Valid() {
		return b, errDiagnosticsDelta
	}
	return next, nil
}

// DiagnosticsReads is the committed grants; empty before the first change.
func (p Policy) DiagnosticsReads(s state.State) (DiagnosticsReadBook, error) {
	b, _, err := p.diagnosticsReads(s)
	return b, err
}

func (p Policy) diagnosticsReads(s state.State) (DiagnosticsReadBook, DiagnosticsReadChange, error) {
	raw, revision, err := readCheckpoint(s, DiagnosticsReadKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return DiagnosticsReadBook{}, DiagnosticsReadChange{}, err
	}
	if raw == nil {
		return DiagnosticsReadBook{Grants: []DiagnosticsReadGrant{}}, DiagnosticsReadChange{}, nil
	}
	var disk diagnosticsReadCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || !disk.Book.Valid() || disk.Book.Revision != revision || disk.Last.To != revision || disk.Last.From+1 != revision || disk.Last.Origin.VerifyOriginal(p.Cluster) != nil || disk.Last.Origin.Change.Action != DiagnosticsReadAction && disk.Last.Origin.Change.Action != AdoptDiagnosticsReadAction || disk.Last.Origin.Change.Action == DiagnosticsReadAction && disk.Last.Origin.Change.Expected != disk.Last.From {
		return DiagnosticsReadBook{}, DiagnosticsReadChange{}, ErrCatalog
	}
	if disk.Book.Grants == nil {
		disk.Book.Grants = []DiagnosticsReadGrant{}
	}
	return disk.Book, disk.Last, nil
}

func (p Policy) reduceDiagnosticsRead(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind != state.Module || cmd.Key != DiagnosticsReadKey {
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
	if err != nil || op.Change.Action != DiagnosticsReadAction && op.Change.Action != AdoptDiagnosticsReadAction || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	if op.Change.Action == AdoptDiagnosticsReadAction {
		current, _, err := p.diagnosticsReads(s)
		if err != nil {
			return nil, state.Invalid
		}
		next, w, code := p.adoptDiagnosticsRead(s, users, current, op.Change)
		if code != state.Applied {
			return w, code
		}
		return p.writeDiagnosticsReads(s, current, next, op)
	}
	var d DiagnosticsReadDelta
	if canonical(op.Change.Payload, &d) != nil {
		return nil, state.Invalid
	}
	for _, g := range d.Grant {
		if u, ok := users.User(g.User); !ok || !u.Enabled {
			return state.Refuse("a listed user does not exist or is disabled")
		}
	}
	current, _, err := p.diagnosticsReads(s)
	if err != nil {
		return nil, state.Invalid
	}
	if op.Change.Expected != current.Revision {
		return nil, state.ConditionFailed
	}
	next, err := current.Apply(op.Change.Expected, d)
	if err != nil {
		return refuseErr("the diagnostics grants cannot change", err)
	}
	return p.writeDiagnosticsReads(s, current, next, op)
}

func (p Policy) writeDiagnosticsReads(s state.State, current, next DiagnosticsReadBook, op UserOperation) (map[string][]byte, state.Code) {
	raw, err := json.Marshal(diagnosticsReadCheckpoint{Schema: 1, Cluster: p.Cluster, Book: next, Last: DiagnosticsReadChange{Origin: op, From: current.Revision, To: next.Revision}})
	if err != nil || len(raw) > 1<<20 {
		return state.Refuse("the diagnostics grants are too large")
	}
	return writeCheckpoint(s, DiagnosticsReadKey, p.Cluster, p.TrustRoot, next.Revision, raw)
}

// diagnosticsReadBook is the DiagnosticsReadKey Raft book (see book.go).
// Granting is for a system administrator who manages the cluster.
var diagnosticsReadBook = Book{
	Key:       DiagnosticsReadKey,
	Actions:   []string{DiagnosticsReadAction, AdoptDiagnosticsReadAction},
	Reduce:    Policy.reduceDiagnosticsRead,
	Authorize: authorizeSystemCluster,
	Events:    rootEvents(diagnosticsReadEvents),
}

func diagnosticsReadEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, _, err := p.diagnosticsReads(before)
	if err != nil {
		return err
	}
	next, last, err := p.diagnosticsReads(after)
	if err != nil || next.Revision == old.Revision {
		return err
	}
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To}
	eventReason(&detail, last.Origin)
	emit("diagnostics-read-changed", "cluster", eventlog.Target{}, detail)
	return nil
}

// AuthorizeDiagnosticsRead checks that session is a current session of an
// account granted node's diagnostics.
func (p Policy) AuthorizeDiagnosticsRead(s state.State, session access.Session, at int64, node string) error {
	current, err := p.Current(s)
	if err != nil {
		return err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return err
	}
	if !lifecycle.ValidID(node) || c.VerifySession(session, p.Cluster, current.Issuer(session.Issuer), at) != nil {
		return access.ErrDenied
	}
	b, err := current.DiagnosticsReads(s)
	if err != nil {
		return err
	}
	if !b.Allows(session.User, node) {
		return access.ErrDenied
	}
	return nil
}

// DiagnosticsReadQuery is the grants read; it takes nothing.
type DiagnosticsReadQuery struct{}

// DiagnosticsReadView is the committed grants.
type DiagnosticsReadView struct {
	Schema uint8
	Book   DiagnosticsReadBook
}

func (v DiagnosticsReadView) Valid() bool { return v.Schema == 1 && v.Book.Valid() }

// ReadDiagnosticsReads is the grants for a system administrator.
func (p Policy) ReadDiagnosticsReads(s state.State, session access.Session, at int64) (DiagnosticsReadView, error) {
	current, err := p.Current(s)
	if err != nil {
		return DiagnosticsReadView{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return DiagnosticsReadView{}, err
	}
	if c.AuthorizeSession(session, p.Cluster, current.Issuer(session.Issuer), at, "", access.ManageCluster, "") != nil || !c.SystemAllowed(session.User) {
		return DiagnosticsReadView{}, access.ErrDenied
	}
	b, err := current.DiagnosticsReads(s)
	if err != nil {
		return DiagnosticsReadView{}, err
	}
	return DiagnosticsReadView{Schema: 1, Book: b}, nil
}
