// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// DNSRecordsKey is the domain records book: for each domain of the ingress
// tree the records the cluster wants published (devel/design/dns-records.md).
// sfcd only keeps them; sfc-web publishes them to the domain's provider.
const DNSRecordsKey = "control/dns-records"

// Domain records actions. Payload DNSRecordsChange; Change.Expected is the
// domain document's Revision (0 before it exists). 0.1.0 baseline: the
// entry names no feature.
const (
	DNSRecordAddAction    = "dns-record-add"
	DNSRecordSetAction    = "dns-record-set"
	DNSRecordRemoveAction = "dns-record-remove"
	DNSSlotAddAction      = "dns-slot-add"
	DNSSlotSetAction      = "dns-slot-set"
	DNSSlotRemoveAction   = "dns-slot-remove"
	DNSRecordsClearAction = "dns-records-clear"
)

var dnsRecordsActions = []string{DNSRecordAddAction, DNSRecordRemoveAction, DNSRecordSetAction, DNSRecordsClearAction, DNSSlotAddAction, DNSSlotRemoveAction, DNSSlotSetAction}

var dnsRecordsOps = map[string]string{
	DNSRecordAddAction:    dnsrecords.OpRecordAdd,
	DNSRecordSetAction:    dnsrecords.OpRecordSet,
	DNSRecordRemoveAction: dnsrecords.OpRecordRemove,
	DNSSlotAddAction:      dnsrecords.OpSlotAdd,
	DNSSlotSetAction:      dnsrecords.OpSlotSet,
	DNSSlotRemoveAction:   dnsrecords.OpSlotRemove,
}

// MaxDNSRecordDomains bounds the book (one document per domain).
const MaxDNSRecordDomains = 4096

// DNSRecordsChange is one delta on one domain's records. Record is for
// record-add and record-set; RecordID for record-remove and the slot
// actions; Slot for slot-add and slot-set; SlotID for slot-remove.
type DNSRecordsChange struct {
	Domain   string
	Record   *dnsrecords.Record `json:",omitempty"`
	RecordID string             `json:",omitempty"`
	Slot     *dnsrecords.Slot   `json:",omitempty"`
	SlotID   string             `json:",omitempty"`
}

// DomainRecords is one domain's document. Owner and Generation are the
// domain's when the document was made (tree.Point Owner and Since); a
// document whose domain is gone or differs in either has left its domain
// (Left): it is shown, but not resolved, published or edited until
// dns-records-clear (tech lead 2026-12-01: a domain added again, above all
// for another tenant, never takes over old records).
type DomainRecords struct {
	Domain     string
	Revision   uint64
	Owner      tree.Owner
	Generation uint64
	Records    dnsrecords.Records
}

// DNSRecordsLast is the last committed change, kept for its event.
type DNSRecordsLast struct {
	Origin   UserOperation
	Domain   string
	From, To uint64
}

type dnsRecordsCheckpoint struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Docs     map[string]DomainRecords
	// Adopted is what an export's item made of a domain's records, by domain;
	// it outlives a cleared or taken-back document.
	Adopted map[string]PolicyAdopted `json:",omitempty"`
	Last    DNSRecordsLast
}

// DNSRecords is the committed book.
type DNSRecords struct {
	Revision uint64
	Docs     map[string]DomainRecords
	Adopted  map[string]PolicyAdopted
}

// DNSRecords reads the committed book; empty before its first change.
func (p Policy) DNSRecords(s state.State) (DNSRecords, error) {
	b, _, err := p.dnsRecords(s)
	return b, err
}

func (p Policy) dnsRecords(s state.State) (DNSRecords, DNSRecordsLast, error) {
	return p.dnsRecordsFull(s)
}

func (p Policy) dnsRecordsFull(s state.State) (DNSRecords, DNSRecordsLast, error) {
	raw, revision, err := readCheckpoint(s, DNSRecordsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return DNSRecords{}, DNSRecordsLast{}, err
	}
	if raw == nil {
		return DNSRecords{Docs: map[string]DomainRecords{}}, DNSRecordsLast{}, nil
	}
	var disk dnsRecordsCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision || disk.Last.To != revision || disk.Last.From+1 != revision || len(disk.Docs) > MaxDNSRecordDomains || disk.Last.Origin.VerifyOriginal(p.Cluster) != nil {
		return DNSRecords{}, DNSRecordsLast{}, ErrCatalog
	}
	switch action := disk.Last.Origin.Change.Action; {
	case action == AdoptDNSRecordsAction:
		if !policyAdoptOrigin(disk.Last.Origin, disk.Last.Domain, disk.Adopted) {
			return DNSRecords{}, DNSRecordsLast{}, ErrCatalog
		}
	case !slices.Contains(dnsRecordsActions, action):
		return DNSRecords{}, DNSRecordsLast{}, ErrCatalog
	}
	for name := range disk.Adopted {
		if !validDNSDomain(name) {
			return DNSRecords{}, DNSRecordsLast{}, ErrCatalog
		}
	}
	for name, d := range disk.Docs {
		if d.Domain != name || !validDNSDomain(name) || d.Revision == 0 || d.Revision > revision || dnsrecords.Stored(d.Records) != nil || len(d.Records) == 0 {
			return DNSRecords{}, DNSRecordsLast{}, ErrCatalog
		}
	}
	if disk.Docs == nil {
		disk.Docs = map[string]DomainRecords{}
	}
	return DNSRecords{Revision: revision, Docs: disk.Docs, Adopted: disk.Adopted}, disk.Last, nil
}

// validDNSDomain is a domain name as the tree keeps it: lower case, no
// trailing dot, no pattern.
func validDNSDomain(d string) bool {
	a, err := tree.Address{Host: d}.Normal()
	return err == nil && a.Host == d && !strings.Contains(d, "*")
}

// domainPoint is the Domain point named d in t (not Pending).
func domainPoint(t tree.Tree, d string) (tree.Point, bool) {
	p, ok := t.Points[tree.PointID(tree.PointHost, tree.Address{Host: d})]
	return p, ok && p.Domain && !p.Pending
}

// Left reports whether doc no longer belongs to the domain of that name in
// t (gone, or another owner or generation).
func (d DomainRecords) Left(t tree.Tree) bool {
	p, ok := domainPoint(t, d.Domain)
	return !ok || p.Owner != d.Owner || p.Since != d.Generation
}

// dnsNodeAddresses are the external addresses of every full member: its
// cluster gateway record (set-node-gateways) External.Addresses while that
// gateway is enabled; a member without one has none.
func (p Policy) dnsNodeAddresses(s state.State) (map[string][]netip.Addr, error) {
	members, err := p.Members(s)
	if err != nil {
		return nil, err
	}
	book, err := p.IngressManagement(s)
	if err != nil {
		return nil, err
	}
	out := map[string][]netip.Addr{}
	for _, e := range members.Entries {
		if !membership.FullMember(e) {
			continue
		}
		var list []netip.Addr
		if r, ok := book.NodeGateways(e.Peer.ID); ok && r.Configuration.External.Enabled {
			list = slices.Clone(r.Configuration.External.Addresses)
		}
		out[e.Peer.ID] = list
	}
	return out, nil
}

// planDNSRecords is the book after one change by session (admin: a
// cluster manager), or a typed refusal (*dnsrecords.Error). The reducer
// and the dns-records-plan read share it.
func (p Policy) planDNSRecords(s state.State, book DNSRecords, action string, q DNSRecordsChange, expected uint64, admin bool) (DNSRecords, error) {
	if book.Revision == ^uint64(0) {
		return book, ErrCatalog
	}
	if !validDNSDomain(q.Domain) {
		return book, &dnsrecords.Error{Code: dnsrecords.CodeInvalid, At: q.Domain, Why: "domain name"}
	}
	trees, err := p.IngressTree(s)
	if err != nil {
		return book, err
	}
	doc, exists := book.Docs[q.Domain]
	if doc.Revision != expected {
		return book, &dnsrecords.Error{Code: dnsrecords.CodeStale, At: q.Domain, Why: "the domain's records changed since read"}
	}
	next := DNSRecords{Revision: book.Revision + 1, Docs: make(map[string]DomainRecords, len(book.Docs)+1), Adopted: book.Adopted}
	for k, v := range book.Docs {
		next.Docs[k] = v
	}
	if action == DNSRecordsClearAction {
		if !exists || !doc.Left(trees.Tree) {
			return book, &dnsrecords.Error{Code: dnsrecords.CodeStale, At: q.Domain, Why: "only records that left their domain are cleared"}
		}
		if q.Record != nil || q.RecordID != "" || q.Slot != nil || q.SlotID != "" {
			return book, &dnsrecords.Error{Code: dnsrecords.CodeInvalid, At: q.Domain, Why: "clear takes only the domain"}
		}
		delete(next.Docs, q.Domain)
		return next, nil
	}
	op, ok := dnsRecordsOps[action]
	if !ok {
		return book, &dnsrecords.Error{Code: dnsrecords.CodeInvalid, Why: "unknown action " + action}
	}
	point, ok := domainPoint(trees.Tree, q.Domain)
	if !ok {
		return book, &dnsrecords.Error{Code: dnsrecords.CodeDomainUnknown, At: q.Domain, Why: "no such domain in the ingress tree"}
	}
	if exists && doc.Left(trees.Tree) {
		return book, &dnsrecords.Error{Code: dnsrecords.CodeStale, At: q.Domain, Why: "records of an earlier domain of this name remain (dns-records-clear first)"}
	}
	if !exists {
		if len(book.Docs) >= MaxDNSRecordDomains {
			return book, &dnsrecords.Error{Code: dnsrecords.CodeFull, At: q.Domain, Why: "too many domains with records"}
		}
		doc = DomainRecords{Domain: q.Domain, Owner: point.Owner, Generation: point.Since}
	}
	change := dnsrecords.Change{Op: op, Record: q.Record, ID: q.RecordID, Slot: q.Slot, SlotID: q.SlotID}
	if (op == dnsrecords.OpRecordAdd || op == dnsrecords.OpRecordSet) != (q.Record != nil) || (op == dnsrecords.OpSlotAdd || op == dnsrecords.OpSlotSet) != (q.Slot != nil) || (op == dnsrecords.OpSlotRemove) != (q.SlotID != "") || (q.Record != nil) == (q.RecordID != "") {
		return book, &dnsrecords.Error{Code: dnsrecords.CodeInvalid, At: q.Domain, Why: "fields do not match " + action}
	}
	records, err := dnsrecords.Apply(doc.Records, change)
	if err != nil {
		return book, err
	}
	// A slot naming a node: a cluster manager's, and the node a member
	// with an address of the slot's family (checked when written only). A
	// slot that keeps its stored node in a record of the same kind is not
	// written again: a tenant changes the TTL of a record holding a
	// manager's node slot, and anyone changes it while that node has no
	// address.
	var added []dnsrecords.Slot
	if q.Record != nil {
		added = q.Record.Slots
	} else if q.Slot != nil {
		added = []dnsrecords.Slot{*q.Slot}
	}
	id := q.RecordID
	if q.Record != nil {
		id = q.Record.ID
	}
	var kind, storedKind string
	for _, r := range records {
		if r.ID == id {
			kind = r.Kind
		}
	}
	stored := map[string]string{}
	for _, r := range doc.Records {
		if r.ID != id {
			continue
		}
		storedKind = r.Kind
		for _, sl := range r.Slots {
			if sl.SourceNode != nil {
				stored[sl.ID] = *sl.SourceNode
			}
		}
	}
	var nodes map[string][]netip.Addr
	for _, sl := range added {
		if sl.SourceNode == nil {
			continue
		}
		if was, ok := stored[sl.ID]; ok && was == *sl.SourceNode && storedKind == kind {
			continue
		}
		if !admin {
			return book, &dnsrecords.Error{Code: dnsrecords.CodeSourceNodeAdmin, At: id + "/" + sl.ID, Why: "only a cluster manager picks a node"}
		}
		if nodes == nil {
			if nodes, err = p.dnsNodeAddresses(s); err != nil {
				return book, err
			}
		}
		list, ok := nodes[*sl.SourceNode]
		if !ok || len(dnsrecords.FamilyAddresses(list, dnsrecords.Family(kind))) == 0 {
			return book, &dnsrecords.Error{Code: dnsrecords.CodeSourceNoAddress, At: id + "/" + sl.ID, Why: "node " + *sl.SourceNode + " has no external address of this family"}
		}
	}
	if len(records) == 0 {
		delete(next.Docs, q.Domain)
		return next, nil
	}
	doc.Records, doc.Revision = records, next.Revision
	next.Docs[q.Domain] = doc
	return next, nil
}

func (p Policy) reduceDNSRecords(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind == state.ModuleWindow {
		return p.reduceStorage(s, cmd)
	}
	if cmd.Kind != state.Module || cmd.Key != DNSRecordsKey {
		return nil, state.Invalid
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
	if err != nil || !slices.Contains(dnsRecordsActions, op.Change.Action) && op.Change.Action != AdoptDNSRecordsAction || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	if op.Change.Action == AdoptDNSRecordsAction {
		return p.adoptDNSRecords(s, users, op)
	}
	var q DNSRecordsChange
	if canonical(op.Change.Payload, &q) != nil {
		return nil, state.Invalid
	}
	book, _, err := p.dnsRecords(s)
	if err != nil {
		return nil, state.Invalid
	}
	admin := users.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, "", access.ManageCluster, "") == nil
	next, err := p.planDNSRecords(s, book, op.Change.Action, q, op.Change.Expected, admin)
	if err != nil {
		if dnsrecords.CodeOf(err) == "" {
			return nil, state.Invalid
		}
		return nil, state.ConditionFailed
	}
	return p.writeDNSRecords(s, next, DNSRecordsLast{Origin: op, Domain: q.Domain, From: book.Revision, To: next.Revision})
}

func (p Policy) writeDNSRecords(s state.State, next DNSRecords, last DNSRecordsLast) (map[string][]byte, state.Code) {
	raw, err := json.Marshal(dnsRecordsCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: next.Revision, Docs: next.Docs, Adopted: next.Adopted, Last: last})
	if err != nil || len(raw) > 32<<20 {
		return nil, state.ConditionFailed
	}
	return writeCheckpoint(s, DNSRecordsKey, p.Cluster, p.TrustRoot, next.Revision, raw)
}

// authorizeDNSRecords: a cluster manager, or for a tenant's domain a
// manager of that tenant's routes (the right that edits its ingress tree).
// clear also lets the tenant that owns the domain of that name now clear
// records left by an earlier one.
func authorizeDNSRecords(p Policy, s state.State, c access.Catalog, op UserOperation) error {
	var q DNSRecordsChange
	if op.Change.Action == AdoptDNSRecordsAction {
		var a exportbundle.Adoption
		if canonical(op.Change.Payload, &a) != nil || !validDNSDomain(a.OldID) {
			return access.ErrInvalid
		}
		q.Domain = a.OldID
	} else if canonical(op.Change.Payload, &q) != nil {
		return access.ErrInvalid
	}
	return p.authorizeDNSRecordsChange(s, c, op.Session, op.At, q)
}

func (p Policy) authorizeDNSRecordsChange(s state.State, c access.Catalog, session access.Session, at int64, q DNSRecordsChange) error {
	issuer := p.Issuer(session.Issuer)
	if c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") == nil {
		return nil
	}
	trees, err := p.IngressTree(s)
	if err != nil {
		return err
	}
	point, ok := domainPoint(trees.Tree, q.Domain)
	if !ok || point.Owner.Kind != tree.OwnerTenant || !validID(point.Owner.Tenant) {
		return access.ErrDenied
	}
	return c.AuthorizeSession(session, p.Cluster, issuer, at, point.Owner.Tenant, access.ManageRoutes, "")
}

// dnsRecordsBook is the DNSRecordsKey Raft book (see book.go). A tenant's
// deletion drops its domains from the tree; its documents then have left
// their domain, so the book needs no TenantGone.
var dnsRecordsBook = Book{
	Key:       DNSRecordsKey,
	Actions:   append(slices.Clone(dnsRecordsActions), AdoptDNSRecordsAction),
	Reduce:    Policy.reduceDNSRecords,
	Authorize: authorizeDNSRecords,
	Events:    rootEvents(dnsRecordsEvents),
}

func dnsRecordsEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, _, err := p.dnsRecords(before)
	if err != nil {
		return err
	}
	next, last, err := p.dnsRecords(after)
	if err != nil || next.Revision == old.Revision {
		return err
	}
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To, Resource: last.Domain, State: last.Origin.Change.Action}
	eventReason(&detail, last.Origin)
	target := eventlog.Target{Host: last.Domain}
	scope := "cluster"
	if d, ok := old.Docs[last.Domain]; ok && d.Owner.Tenant != "" {
		target.Tenant, scope = d.Owner.Tenant, "tenant"
	} else if d, ok := next.Docs[last.Domain]; ok && d.Owner.Tenant != "" {
		target.Tenant, scope = d.Owner.Tenant, "tenant"
	}
	emit("dns-records-changed", scope, target, detail)
	return nil
}

// DNSRecordsQuery reads one domain's records, or with Domain empty the
// summary of every document the session may read.
type DNSRecordsQuery struct {
	Domain string `json:",omitempty"`
}

// DNSRecordsView is the dns-records read. With a Domain: Doc (nil before
// its first record), whether it Left its domain, and each slot's values
// ("<record>/<slot>"; none for a document that left). Without: Summary.
type DNSRecordsView struct {
	Schema   uint8
	BookRoot uint64
	Doc      *DomainRecords                   `json:",omitempty"`
	Left     bool                             `json:",omitempty"`
	Slots    map[string]dnsrecords.Resolution `json:",omitempty"`
	Summary  []DNSRecordsSummary              `json:",omitempty"`
}

// DNSRecordsSummary is one document in the list read.
type DNSRecordsSummary struct {
	Domain     string
	Revision   uint64
	Records    int
	Unresolved int  `json:",omitempty"`
	Left       bool `json:",omitempty"`
}

// ReadDNSRecords is the dns-records read: a cluster manager reads every
// document; a tenant reader the documents of the tenant's domains (and
// none that left them).
func (p Policy) ReadDNSRecords(s state.State, session access.Session, at int64, q DNSRecordsQuery) (DNSRecordsView, error) {
	current, err := p.Current(s)
	if err != nil {
		return DNSRecordsView{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return DNSRecordsView{}, err
	}
	issuer := current.Issuer(session.Issuer)
	admin := c.AuthorizeSession(session, p.Cluster, issuer, at, "", access.ManageCluster, "") == nil
	trees, err := current.IngressTree(s)
	if err != nil {
		return DNSRecordsView{}, err
	}
	book, err := current.DNSRecords(s)
	if err != nil {
		return DNSRecordsView{}, err
	}
	nodes, err := current.dnsNodeAddresses(s)
	if err != nil {
		return DNSRecordsView{}, err
	}
	readable := func(domain string) bool {
		if admin {
			return true
		}
		point, ok := domainPoint(trees.Tree, domain)
		return ok && point.Owner.Kind == tree.OwnerTenant && c.AuthorizeSession(session, p.Cluster, issuer, at, point.Owner.Tenant, access.Read, "") == nil
	}
	v := DNSRecordsView{Schema: 1, BookRoot: s.Object(DNSRecordsKey).Revision}
	if q.Domain == "" {
		for name, d := range book.Docs {
			left := d.Left(trees.Tree)
			if !readable(name) || left && !admin {
				continue
			}
			row := DNSRecordsSummary{Domain: name, Revision: d.Revision, Records: len(d.Records), Left: left}
			if !left {
				for _, r := range dnsrecords.Resolve(d.Records, nodes) {
					if r.Unresolved != "" {
						row.Unresolved++
					}
				}
			}
			v.Summary = append(v.Summary, row)
		}
		slices.SortFunc(v.Summary, func(a, b DNSRecordsSummary) int { return strings.Compare(a.Domain, b.Domain) })
		return v, nil
	}
	if !validDNSDomain(q.Domain) {
		return DNSRecordsView{}, ErrCatalog
	}
	if !readable(q.Domain) {
		return DNSRecordsView{}, access.ErrDenied
	}
	d, ok := book.Docs[q.Domain]
	if !ok {
		return v, nil
	}
	if d.Left(trees.Tree) {
		if !admin {
			// The document belongs to an earlier domain of this name.
			return DNSRecordsView{Schema: 1, BookRoot: v.BookRoot, Left: true}, nil
		}
		v.Doc, v.Left = &d, true
		return v, nil
	}
	v.Doc, v.Slots = &d, dnsrecords.Resolve(d.Records, nodes)
	return v, nil
}

// DNSRecordsPlanQuery plans one change without writing it.
type DNSRecordsPlanQuery struct {
	Action   string
	Change   DNSRecordsChange
	Expected uint64
}

// DNSRecordsPlanReply is the plan: the document Revision the change would
// write, or the typed refusal (Code, At, Why).
type DNSRecordsPlanReply struct {
	Revision uint64 `json:",omitempty"`
	Code     string `json:",omitempty"`
	At       string `json:",omitempty"`
	Why      string `json:",omitempty"`
}

// PlanDNSRecords is dns-records-plan: what the FSM would do with the
// change, with its DNS_* refusal (the FSM only answers ConditionFailed).
func (p Policy) PlanDNSRecords(s state.State, session access.Session, at int64, q DNSRecordsPlanQuery) (DNSRecordsPlanReply, error) {
	current, err := p.Current(s)
	if err != nil {
		return DNSRecordsPlanReply{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return DNSRecordsPlanReply{}, err
	}
	if !slices.Contains(dnsRecordsActions, q.Action) {
		return DNSRecordsPlanReply{}, ErrCatalog
	}
	if current.authorizeDNSRecordsChange(s, c, session, at, q.Change) != nil {
		return DNSRecordsPlanReply{}, access.ErrDenied
	}
	admin := c.AuthorizeSession(session, p.Cluster, current.Issuer(session.Issuer), at, "", access.ManageCluster, "") == nil
	book, err := current.DNSRecords(s)
	if err != nil {
		return DNSRecordsPlanReply{}, err
	}
	next, err := current.planDNSRecords(s, book, q.Action, q.Change, q.Expected, admin)
	var refused *dnsrecords.Error
	if errors.As(err, &refused) {
		return DNSRecordsPlanReply{Code: refused.Code, At: refused.At, Why: refused.Why}, nil
	}
	if err != nil {
		return DNSRecordsPlanReply{}, err
	}
	return DNSRecordsPlanReply{Revision: next.Docs[q.Change.Domain].Revision}, nil
}
