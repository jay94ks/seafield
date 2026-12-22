// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/permit"
)

// PortPermitsKey is the book of the port ranges an administrator grants a
// tenant on a node for tcp and udp ingress (ingress-l4.md 1): tcp and udp
// have no host name to be granted by domain ownership.
const PortPermitsKey = "control/port-permits"

// Port permit actions.
const (
	GrantPortPermitAction  = "grant-port-permit"
	RevokePortPermitAction = "revoke-port-permit"
)

// PortPermitChange is the payload of both actions: the exact range.
type PortPermitChange struct {
	Tenant, Node string
	Lo, Hi       uint16
}

// PortPermitView is one grant as a reader sees it.
type PortPermitView struct {
	Tenant, Node string
	Lo, Hi       uint16
}

// PortPermitRefused is the reason code of a refused port permit change.
const PortPermitRefused = "PORT_PERMIT_REFUSED"

// PortPermits reads the book; an empty one when nothing was granted yet.
func (p Policy) PortPermits(s state.State) (permit.PortBook, error) {
	b := permit.NewPortBook(p.Cluster)
	raw, revision, err := readCheckpoint(s, PortPermitsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return b, err
	}
	if raw == nil {
		return b, nil
	}
	if canonical(raw, &b) != nil || b.Cluster != p.Cluster || b.Revision != revision || b.Validate() != nil {
		return b, ErrCatalog
	}
	return b, nil
}

// authorizePortPermit: only a cluster manager grants or revokes ports.
func (p Policy) authorizePortPermit(c access.Catalog, op UserOperation) error {
	if c.OperationAllowed(op.Session, op.Change.Action) != nil {
		return access.ErrDenied
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "")
}

// ExplainPortPermit replays a port permit change on the local view and names
// the check that refuses it, with the expected and the actual values, for the
// node's log. It decides nothing: the committed result is the cluster's.
func (p Policy) ExplainPortPermit(s state.State, cmd state.Command) string {
	var why string
	q := p
	q.why = &why
	writes, code := q.reducePortPermits(s, cmd)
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

// The committed texts of a refused change are fixed in this file: they do
// not change with the build, and the details (the other tenant, the range
// it holds) go to the node's log through ExplainPortPermit.
func (p Policy) reducePortPermits(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Key != PortPermitsKey || cmd.Kind != state.Module {
		p.note("the command is not a module command of " + PortPermitsKey)
		return nil, state.Forbidden
	}
	first := p
	p, err := p.Current(s)
	if err != nil {
		first.note("the cluster's current installation does not read: " + err.Error())
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		p.note("the account catalog does not read: " + err.Error())
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil {
		p.note("the signed operation does not verify: " + err.Error())
		return nil, state.Forbidden
	}
	if err := p.authorizePortPermit(users, op); err != nil {
		p.note("the session may not grant or revoke port permits (needs ManageCluster and the action in its ceiling): " + err.Error())
		return nil, state.Forbidden
	}
	var q PortPermitChange
	if canonical(op.Change.Payload, &q) != nil || !validID(q.Tenant) || q.Node == "" || len(q.Node) > 128 || q.Lo == 0 || q.Lo > q.Hi {
		p.note(fmt.Sprintf("the payload is malformed: tenant=%q node=%q range=%d-%d (the tenant must be a valid id, the node set, and 1 <= lo <= hi)", q.Tenant, q.Node, q.Lo, q.Hi))
		return nil, state.Invalid
	}
	b, err := p.PortPermits(s)
	if err != nil {
		p.note("the port permit book does not read: " + err.Error())
		return nil, state.Invalid
	}
	if op.Change.Expected != b.Revision {
		p.note(fmt.Sprintf("the book is at revision %d, the change expected %d", b.Revision, op.Change.Expected))
		return nil, state.ConditionFailed
	}
	refuse := func(fixed, detail string) (map[string][]byte, state.Code) {
		p.note(detail)
		return state.RefuseCode(PortPermitRefused, fixed)
	}
	switch op.Change.Action {
	case GrantPortPermitAction:
		if row, ok := users.Tenant(q.Tenant); !ok || row.Phase == access.TenantDeleted {
			return refuse("port permit: there is no such tenant", "tenant "+q.Tenant+" does not exist or is deleted")
		}
		members, err := p.Members(s)
		if err != nil {
			p.note("the member directory does not read: " + err.Error())
			return nil, state.Invalid
		}
		if _, ok := members.Entry(q.Node); !ok || members.Gone(q.Node) {
			return refuse("port permit: there is no such node in this cluster", "node "+q.Node+" is not a current member")
		}
		if b, err = b.Grant(permit.PortPermit{Tenant: q.Tenant, Node: q.Node, Lo: q.Lo, Hi: q.Hi}, op.Change.Expected); err != nil {
			var overlap *permit.OverlapError
			switch {
			case errors.As(err, &overlap):
				return refuse("port permit: the range overlaps a grant on node "+q.Node, overlap.Error())
			case errors.Is(err, permit.ErrPortBookFull):
				return refuse("port permit: the book is full", err.Error())
			}
			return refuse("port permit: the grant is not valid", err.Error())
		}
	case RevokePortPermitAction:
		if b, err = b.Revoke(q.Tenant, q.Node, q.Lo, q.Hi, op.Change.Expected); err != nil {
			return refuse("port permit: there is no such grant on node "+q.Node, fmt.Sprintf("no grant %d-%d to revoke: %s", q.Lo, q.Hi, b.Checked(q.Tenant, q.Node)))
		}
	default:
		p.note("the action " + op.Change.Action + " is not a port permit action")
		return nil, state.Invalid
	}
	raw, err := json.Marshal(b)
	if err != nil {
		p.note("the book does not encode: " + err.Error())
		return nil, state.Invalid
	}
	return writeCheckpoint(s, PortPermitsKey, p.Cluster, p.TrustRoot, b.Revision, raw)
}

// portPermitsBook is the PortPermitsKey book (books.go).
var portPermitsBook = Book{
	Key:       PortPermitsKey,
	Actions:   []string{GrantPortPermitAction, RevokePortPermitAction},
	Authorize: catalogScope(Policy.authorizePortPermit),
	Reduce:    Policy.reducePortPermits,
}
