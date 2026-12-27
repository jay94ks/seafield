// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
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
	// MaxTransitRate bounds Rate (bytes per second): 10 Gbit/s.
	MaxTransitRate = 1_250_000_000
	// TransitPermitRefused is the reason code of a refused change.
	TransitPermitRefused = "TRANSIT_PERMIT_REFUSED"
	// MaxTransitFlowLimit bounds Flows: the node's own flow table.
	MaxTransitFlowLimit = 64 << 10
	// MaxTransitNetworks bounds the networks of one permit.
	MaxTransitNetworks = 64
	// MaxTransitPermits bounds the relays of one cluster.
	MaxTransitPermits = 64
	// MaxTransitMembers bounds the members one relay carries between.
	MaxTransitMembers = 256
)

// TransitPermitGrant sets the permit of Relay: it carries every pair of
// Members. A grant to a relay that has a permit replaces it.
type TransitPermitGrant struct {
	Relay   string
	Members []string
	// Rate is the most bytes per second the relay carries under this permit,
	// all its sessions together. It is required: a permit without a rate is
	// refused, there is no default.
	Rate uint32
	// Flows is a lower limit on the relay's flow table (0 = the node's own
	// 64Ki).
	Flows uint32 `json:",omitempty"`
	// Control lets the relay carry SFCP sessions between the members (T1).
	Control bool `json:",omitempty"`
	// Networks lets the relay carry the user packets (T2) of these networks,
	// each as "tenant/name". They are carried once the relay data path for
	// user packets exists; until then the permit only records them.
	Networks []string `json:",omitempty"`
}

// TransitPermitRevoke removes the permit of Relay.
type TransitPermitRevoke struct{ Relay string }

// TransitPermit is one entry of the book. Members is sorted and distinct, and
// never holds Relay.
type TransitPermit struct {
	Relay    string
	Members  []string
	Rate     uint32
	Flows    uint32   `json:",omitempty"`
	Control  bool     `json:",omitempty"`
	Networks []string `json:",omitempty"` // sorted, distinct
}

// TransitPermits is the committed book.
type TransitPermits struct {
	Schema   int
	Cluster  [32]byte
	Revision uint64
	Permits  []TransitPermit // sorted by Relay
}

// PermitOf is the permit of relay.
func (b TransitPermits) PermitOf(relay string) (TransitPermit, bool) {
	for _, p := range b.Permits {
		if p.Relay == relay {
			return p, true
		}
	}
	return TransitPermit{}, false
}

// Carries reports whether relay may carry control traffic (T1: the SFCP
// sessions of two members) between a and b: its permit names Control, both
// are Members of it, they differ, and each still counts under current (a
// removed node simply stops counting; nothing is written for it).
func (b TransitPermits) Carries(relay, a, c string, current func(string) bool) bool {
	if a == c || relay == a || relay == c {
		return false
	}
	for _, p := range b.Permits {
		if p.Relay != relay {
			continue
		}
		return p.Control && slices.Contains(p.Members, a) && slices.Contains(p.Members, c) && current(a) && current(c) && current(relay)
	}
	return false
}

// CarriesPair reports whether relay may carry anything at all between a and c:
// it names Control or at least one network, both are Members, they differ and
// each still counts. The relay judges only this (it sees ciphertext); the ends
// judge each frame (Carries for control traffic, CarriesNetwork for a
// network's user packets).
func (b TransitPermits) CarriesPair(relay, a, c string, current func(string) bool) bool {
	if a == c || relay == a || relay == c {
		return false
	}
	for _, p := range b.Permits {
		if p.Relay != relay {
			continue
		}
		return (p.Control || len(p.Networks) > 0) && slices.Contains(p.Members, a) && slices.Contains(p.Members, c) && current(a) && current(c) && current(relay)
	}
	return false
}

// CarriesNetwork reports whether relay may carry the user packets (T2) of
// network ("tenant/name") between a and c.
func (b TransitPermits) CarriesNetwork(relay, a, c, network string, current func(string) bool) bool {
	if !b.CarriesPair(relay, a, c, current) {
		return false
	}
	p, _ := b.PermitOf(relay)
	return slices.Contains(p.Networks, network)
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
	if p.Relay == "" || len(p.Relay) > 128 || len(p.Members) < 2 || len(p.Members) > MaxTransitMembers ||
		p.Rate == 0 || p.Rate > MaxTransitRate || p.Flows > MaxTransitFlowLimit ||
		!p.Control && len(p.Networks) == 0 || len(p.Networks) > MaxTransitNetworks {
		return false
	}
	for i, n := range p.Networks {
		if !validTransitNetwork(n) || i > 0 && p.Networks[i-1] >= n {
			return false
		}
	}
	for i, m := range p.Members {
		if m == "" || len(m) > 128 || m == p.Relay || i > 0 && p.Members[i-1] >= m {
			return false
		}
	}
	return true
}

// validTransitNetwork is "tenant/name": a network is named by its tenant and
// its logical name, and the same name can exist in two tenants.
func validTransitNetwork(n string) bool {
	t, name, ok := strings.Cut(n, "/")
	return ok && t != "" && name != "" && len(n) <= 256 && !strings.Contains(name, "/")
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
	// The feature is the proof that every member reads this book; an entry
	// without it never changes state.
	if !cmd.Uses(buildinfo.From(buildinfo.NetworkTransitV1)) {
		p.note("the entry does not name " + buildinfo.NetworkTransitV1.String() + ", which a transit permit change needs")
		return nil, state.Invalid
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
		if q.Rate == 0 {
			return refuse("transit permit: the permit needs a rate (bytes per second)", "relay "+q.Relay+" has no rate")
		}
		if q.Rate > MaxTransitRate {
			return refuse("transit permit: the rate is above the most a permit may carry", fmt.Sprintf("relay %s asks for rate %d", q.Relay, q.Rate))
		}
		if q.Flows > MaxTransitFlowLimit {
			return refuse("transit permit: the flow limit is above the relay's flow table", fmt.Sprintf("relay %s asks for %d flows", q.Relay, q.Flows))
		}
		networks := slices.Clone(q.Networks)
		slices.Sort(networks)
		networks = slices.Compact(networks)
		switch {
		case len(networks) != len(q.Networks):
			return refuse("transit permit: a network is named twice", "the networks of relay "+q.Relay+" name one twice")
		case len(networks) > MaxTransitNetworks:
			return refuse("transit permit: too many networks", fmt.Sprintf("relay %s names %d networks", q.Relay, len(networks)))
		case !q.Control && len(networks) == 0:
			return refuse("transit permit: the permit carries nothing (name control traffic or a network)", "relay "+q.Relay+" has neither control traffic nor a network")
		}
		for _, n := range networks {
			if !validTransitNetwork(n) {
				return refuse("transit permit: a network is named tenant/name", "relay "+q.Relay+" names a network that is not tenant/name")
			}
		}
		if len(networks) == 0 {
			networks = nil
		}
		entry := TransitPermit{Relay: q.Relay, Members: members, Rate: q.Rate, Flows: q.Flows, Control: q.Control, Networks: networks}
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
	Rate      uint32
	Flows     uint32   `json:",omitempty"`
	Control   bool     `json:",omitempty"`
	Networks  []string `json:",omitempty"`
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
		row := TransitPermitRow{Relay: p.Relay, RelayGone: gone(p.Relay), Members: slices.Clone(p.Members), Rate: p.Rate, Flows: p.Flows, Control: p.Control, Networks: slices.Clone(p.Networks)}
		for _, m := range p.Members {
			if gone(m) {
				row.Gone = append(row.Gone, m)
			}
		}
		out.Permits = append(out.Permits, row)
	}
	return out
}
