// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// TransitPermitsKey is the book of the nodes that may relay SFCP transit
// sessions between members (relay-0.2.md 2-1). A relay is given a limited
// permit, like an ingress gateway: it carries the pairs among the members
// named in its entry and nothing else, and it is not a network member for
// that. The book holds only what an administrator decided; which paths are
// in use and how much they carry is live and never written here.
const TransitPermitsKey = "control/transit-permits"

// Transit permit actions. Payload TransitPermitGrant / TransitPermitRevoke;
// Change.Expected is the book revision.
const (
	GrantTransitPermitAction  = "grant-transit-permit"
	RevokeTransitPermitAction = "revoke-transit-permit"
)

const (
	// MaxTransitPermits bounds the relays of one cluster.
	MaxTransitPermits = 64
	// MaxTransitMembers bounds the members one relay carries between.
	MaxTransitMembers = 256
	// TransitPermitRefused is the reason code of a refused change.
	TransitPermitRefused = "TRANSIT_PERMIT_REFUSED"
)

// TransitPermitGrant sets the permit of Relay: it carries every pair of
// Members. A grant to a relay that has a permit replaces it.
type TransitPermitGrant struct {
	Relay   string
	Members []string
}

// TransitPermitRevoke removes the permit of Relay.
type TransitPermitRevoke struct{ Relay string }

// TransitPermit is one entry of the book. Members is sorted and distinct, and
// never holds Relay.
type TransitPermit struct {
	Relay   string
	Members []string
}

// TransitPermits is the committed book.
type TransitPermits struct {
	Schema   int
	Cluster  [32]byte
	Revision uint64
	Permits  []TransitPermit // sorted by Relay
}

// Carries reports whether relay may carry datagrams between a and b: both
// are Members of relay's permit, they differ, and each still counts under
// current (a removed node simply stops counting; nothing is written for it).
func (b TransitPermits) Carries(relay, a, c string, current func(string) bool) bool {
	if a == c || relay == a || relay == c {
		return false
	}
	for _, p := range b.Permits {
		if p.Relay != relay {
			continue
		}
		return slices.Contains(p.Members, a) && slices.Contains(p.Members, c) && current(a) && current(c) && current(relay)
	}
	return false
}

// RelaysFor lists the relays that may carry between a and c.
func (b TransitPermits) RelaysFor(a, c string, current func(string) bool) []string {
	var out []string
	for _, p := range b.Permits {
		if b.Carries(p.Relay, a, c, current) {
			out = append(out, p.Relay)
		}
	}
	return out
}

func (b TransitPermits) valid(cluster [32]byte, revision uint64) bool {
	if b.Schema != 1 || b.Cluster != cluster || b.Revision != revision || len(b.Permits) > MaxTransitPermits {
		return false
	}
	for i, p := range b.Permits {
		if !validTransitPermit(p) || i > 0 && b.Permits[i-1].Relay >= p.Relay {
			return false
		}
	}
	return true
}

func validTransitPermit(p TransitPermit) bool {
	if p.Relay == "" || len(p.Relay) > 128 || len(p.Members) < 2 || len(p.Members) > MaxTransitMembers {
		return false
	}
	for i, m := range p.Members {
		if m == "" || len(m) > 128 || m == p.Relay || i > 0 && p.Members[i-1] >= m {
			return false
		}
	}
	return true
}

// TransitPermits reads the committed book; before its first change it is
// empty.
func (p Policy) TransitPermits(s state.State) (TransitPermits, error) {
	raw, revision, err := readCheckpoint(s, TransitPermitsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return TransitPermits{}, err
	}
	if raw == nil {
		return TransitPermits{Schema: 1, Cluster: p.Cluster}, nil
	}
	var b TransitPermits
	if canonical(raw, &b) != nil || !b.valid(p.Cluster, revision) {
		return TransitPermits{}, ErrCatalog
	}
	return b, nil
}

// authorizeTransitPermit: only a cluster manager grants or revokes relays.
func (p Policy) authorizeTransitPermit(c access.Catalog, op UserOperation) error {
	if c.OperationAllowed(op.Session, op.Change.Action) != nil {
		return access.ErrDenied
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "")
}

// ExplainTransitPermit replays a change on the local view and names the
// check that refuses it, with the values, for the node's log.
func (p Policy) ExplainTransitPermit(s state.State, cmd state.Command) string {
	var why string
	q := p
	q.why = &why
	writes, code := q.reduceTransitPermits(s, cmd)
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

// The committed texts of a refused change are fixed in this file; the nodes
// they concern go to the node's log through ExplainTransitPermit.
func (p Policy) reduceTransitPermits(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Key != TransitPermitsKey || cmd.Kind != state.Module {
		p.note("the command is not a module command of " + TransitPermitsKey)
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
	if err := p.authorizeTransitPermit(users, op); err != nil {
		p.note("the session may not grant or revoke transit permits (needs ManageCluster and the action in its ceiling): " + err.Error())
		return nil, state.Forbidden
	}
	b, err := p.TransitPermits(s)
	if err != nil {
		p.note("the transit permit book does not read: " + err.Error())
		return nil, state.Invalid
	}
	if op.Change.Expected != b.Revision || b.Revision == ^uint64(0) {
		p.note(fmt.Sprintf("the book is at revision %d, the change expected %d", b.Revision, op.Change.Expected))
		return nil, state.ConditionFailed
	}
	refuse := func(fixed, detail string) (map[string][]byte, state.Code) {
		p.note(detail)
		return state.RefuseCode(TransitPermitRefused, fixed)
	}
	permits := slices.Clone(b.Permits)
	switch op.Change.Action {
	case GrantTransitPermitAction:
		var q TransitPermitGrant
		if canonical(op.Change.Payload, &q) != nil || q.Relay == "" || len(q.Relay) > 128 || len(q.Members) > MaxTransitMembers {
			p.note(fmt.Sprintf("the payload is malformed: relay=%q with %d members", q.Relay, len(q.Members)))
			return nil, state.Invalid
		}
		members := slices.Clone(q.Members)
		slices.Sort(members)
		members = slices.Compact(members)
		if len(members) != len(q.Members) {
			return refuse("transit permit: a member is named twice", "the member list of relay "+q.Relay+" names a node twice")
		}
		if slices.Contains(members, q.Relay) {
			return refuse("transit permit: a relay cannot carry itself", "relay "+q.Relay+" lists itself as a member")
		}
		if len(members) < 2 {
			return refuse("transit permit: a relay needs at least two members to carry between", fmt.Sprintf("relay %s has %d members", q.Relay, len(members)))
		}
		dir, err := p.Members(s)
		if err != nil {
			p.note("the member directory does not read: " + err.Error())
			return nil, state.Invalid
		}
		for _, n := range append([]string{q.Relay}, members...) {
			if _, ok := dir.Entry(n); !ok || dir.Gone(n) {
				return refuse("transit permit: there is no such node in this cluster", "node "+n+" is not a current member")
			}
		}
		entry := TransitPermit{Relay: q.Relay, Members: members}
		i, found := slices.BinarySearchFunc(permits, q.Relay, func(e TransitPermit, r string) int { return cmpString(e.Relay, r) })
		switch {
		case found:
			permits[i] = entry
		case len(permits) >= MaxTransitPermits:
			return refuse("transit permit: the book is full", "the book holds the most relays it may")
		default:
			permits = slices.Insert(permits, i, entry)
		}
	case RevokeTransitPermitAction:
		var q TransitPermitRevoke
		if canonical(op.Change.Payload, &q) != nil || q.Relay == "" || len(q.Relay) > 128 {
			p.note(fmt.Sprintf("the payload is malformed: relay=%q", q.Relay))
			return nil, state.Invalid
		}
		i, found := slices.BinarySearchFunc(permits, q.Relay, func(e TransitPermit, r string) int { return cmpString(e.Relay, r) })
		if !found {
			return refuse("transit permit: that node has no permit", "relay "+q.Relay+" has no permit to revoke")
		}
		permits = slices.Delete(permits, i, i+1)
	default:
		p.note("the action " + op.Change.Action + " is not a transit permit action")
		return nil, state.Invalid
	}
	next := TransitPermits{Schema: 1, Cluster: p.Cluster, Revision: b.Revision + 1, Permits: permits}
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > 1<<20 {
		p.note("the book does not encode or is too large")
		return nil, state.Invalid
	}
	return writeCheckpoint(s, TransitPermitsKey, p.Cluster, p.TrustRoot, next.Revision, raw)
}

func cmpString(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// transitPermitsBook is the TransitPermitsKey book (books.go).
var transitPermitsBook = Book{
	Key:       TransitPermitsKey,
	Actions:   []string{GrantTransitPermitAction, RevokeTransitPermitAction},
	Authorize: catalogScope(Policy.authorizeTransitPermit),
	Reduce:    Policy.reduceTransitPermits,
}

// TransitPermitQuery asks for the transit permit book. It takes no
// parameters: the book is small and only a system administrator reads it.
type TransitPermitQuery struct{}

// TransitPermitRow is one relay of the page. Gone lists the members that are
// no longer members of the cluster: they stay in the entry (nothing is
// written for a removed node) and count for nothing.
type TransitPermitRow struct {
	Relay     string
	RelayGone bool `json:",omitempty"`
	Members   []string
	Gone      []string `json:",omitempty"`
}

// TransitPermitPage is the answer: the book's revision (the Expected of the
// write actions) and one row per relay.
type TransitPermitPage struct {
	Schema   uint8
	Revision uint64
	Permits  []TransitPermitRow
}

// TransitPermitPageOf marks, for each entry, the nodes that are gone. gone
// says whether a node id is no longer a current member.
func TransitPermitPageOf(b TransitPermits, gone func(string) bool) TransitPermitPage {
	out := TransitPermitPage{Schema: 1, Revision: b.Revision, Permits: []TransitPermitRow{}}
	for _, p := range b.Permits {
		row := TransitPermitRow{Relay: p.Relay, RelayGone: gone(p.Relay), Members: slices.Clone(p.Members)}
		for _, m := range p.Members {
			if gone(m) {
				row.Gone = append(row.Gone, m)
			}
		}
		out.Permits = append(out.Permits, row)
	}
	return out
}
