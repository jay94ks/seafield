// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Domain records (control/dns-records) in the fake: the same judgement as
// sfcd's planDNSRecords over the fake's ingress tree and node gateway
// records, with the shape, checks and deltas of package dnsrecords. A
// cluster manager writes any domain; a tenant domain also its tenant's
// managers (ManageRoutes). SourceNode slots are a cluster manager's.

func (w *world) dnsBook() control.DNSRecords {
	if w.dnsRecords.Docs == nil {
		w.dnsRecords.Docs = map[string]control.DomainRecords{}
	}
	return w.dnsRecords
}

// dnsDomainPoint is the domain point named d (not pending).
func (w *world) dnsDomainPoint(d string) (tree.Point, bool) {
	p, ok := w.ingressBook().Tree.Points[tree.PointID(tree.PointHost, tree.Address{Host: d})]
	return p, ok && p.Domain && !p.Pending
}

// dnsNodeAddresses: every member's external addresses from its cluster
// gateway record while that gateway is enabled (none from node.yaml).
func (w *world) dnsNodeAddresses() map[string][]netip.Addr {
	out := map[string][]netip.Addr{}
	for _, m := range w.members {
		if m.Phase == NodePhasePending || m.Phase == NodePhaseRemoved {
			continue
		}
		var list []netip.Addr
		if r, ok := w.ireal.nodeGateways(m.ID); ok && r.Configuration.External.Enabled {
			list = slices.Clone(r.Configuration.External.Addresses)
		}
		out[m.ID] = list
	}
	return out
}

func (w *world) dnsRecordsWriter(user, domain string) bool {
	if w.admin(user) {
		return true
	}
	p, ok := w.dnsDomainPoint(domain)
	return ok && p.Owner.Kind == tree.OwnerTenant && w.canManage(user, p.Owner.Tenant)
}

func (w *world) dnsRecordsReader(user, domain string) bool {
	if w.admin(user) {
		return true
	}
	p, ok := w.dnsDomainPoint(domain)
	return ok && p.Owner.Kind == tree.OwnerTenant && w.canRead(user, p.Owner.Tenant)
}

var fakeDNSOps = map[string]string{
	ActionDNSRecordAdd:    dnsrecords.OpRecordAdd,
	ActionDNSRecordSet:    dnsrecords.OpRecordSet,
	ActionDNSRecordRemove: dnsrecords.OpRecordRemove,
	ActionDNSSlotAdd:      dnsrecords.OpSlotAdd,
	ActionDNSSlotSet:      dnsrecords.OpSlotSet,
	ActionDNSSlotRemove:   dnsrecords.OpSlotRemove,
}

func dnsRefuse(code, at, why string) error {
	return &dnsrecords.Error{Code: code, At: at, Why: why}
}

// planDNSRecords mirrors sfcd's: the book after one change, or a
// *dnsrecords.Error.
func (w *world) planDNSRecords(action string, q control.DNSRecordsChange, expected uint64, admin bool) (control.DNSRecords, error) {
	book := w.dnsBook()
	doc, exists := book.Docs[q.Domain]
	if doc.Revision != expected {
		return book, dnsRefuse(dnsrecords.CodeStale, q.Domain, "the domain's records changed since read")
	}
	next := control.DNSRecords{Revision: book.Revision + 1, Docs: make(map[string]control.DomainRecords, len(book.Docs)+1)}
	for k, v := range book.Docs {
		next.Docs[k] = v
	}
	t := w.ingressBook().Tree
	if action == ActionDNSRecordsClear {
		if !exists || !doc.Left(t) {
			return book, dnsRefuse(dnsrecords.CodeStale, q.Domain, "only records that left their domain are cleared")
		}
		delete(next.Docs, q.Domain)
		return next, nil
	}
	op, ok := fakeDNSOps[action]
	if !ok {
		return book, dnsRefuse(dnsrecords.CodeInvalid, "", "unknown action "+action)
	}
	point, ok := w.dnsDomainPoint(q.Domain)
	if !ok {
		return book, dnsRefuse(dnsrecords.CodeDomainUnknown, q.Domain, "no such domain in the ingress tree")
	}
	if exists && doc.Left(t) {
		return book, dnsRefuse(dnsrecords.CodeStale, q.Domain, "records of an earlier domain of this name remain (dns-records-clear first)")
	}
	if !exists {
		doc = control.DomainRecords{Domain: q.Domain, Owner: point.Owner, Generation: point.Since}
	}
	if (op == dnsrecords.OpRecordAdd || op == dnsrecords.OpRecordSet) != (q.Record != nil) || (op == dnsrecords.OpSlotAdd || op == dnsrecords.OpSlotSet) != (q.Slot != nil) || (op == dnsrecords.OpSlotRemove) != (q.SlotID != "") || (q.Record != nil) == (q.RecordID != "") {
		return book, dnsRefuse(dnsrecords.CodeInvalid, q.Domain, "fields do not match "+action)
	}
	records, err := dnsrecords.Apply(doc.Records, dnsrecords.Change{Op: op, Record: q.Record, ID: q.RecordID, Slot: q.Slot, SlotID: q.SlotID})
	if err != nil {
		return book, err
	}
	var added []dnsrecords.Slot
	if q.Record != nil {
		added = q.Record.Slots
	} else if q.Slot != nil {
		added = []dnsrecords.Slot{*q.Slot}
	}
	var kind string
	for _, r := range records {
		if q.Record != nil && r.ID == q.Record.ID || r.ID == q.RecordID {
			kind = r.Kind
		}
	}
	nodes := w.dnsNodeAddresses()
	for _, sl := range added {
		if sl.SourceNode == nil {
			continue
		}
		if !admin {
			return book, dnsRefuse(dnsrecords.CodeSourceNodeAdmin, sl.ID, "only a cluster manager picks a node")
		}
		if list, ok := nodes[*sl.SourceNode]; !ok || len(dnsrecords.FamilyAddresses(list, dnsrecords.Family(kind))) == 0 {
			return book, dnsRefuse(dnsrecords.CodeSourceNoAddress, sl.ID, "node "+*sl.SourceNode+" has no external address of this family")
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

func (c *fakeConn) DNSRecords(ctx context.Context, domain string) (DNSRecordsRead, error) {
	const m = "dns-records"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return DNSRecordsRead{}, err
	}
	defer c.unlock()
	w := c.f.w
	admin := w.admin(user)
	t := w.ingressBook().Tree
	nodes := w.dnsNodeAddresses()
	v := DNSRecordsRead{Schema: 1, BookRoot: w.keyRoot(control.DNSRecordsKey)}
	book := w.dnsBook()
	if domain == "" {
		for name, d := range book.Docs {
			left := d.Left(t)
			if !w.dnsRecordsReader(user, name) || left && !admin {
				continue
			}
			row := control.DNSRecordsSummary{Domain: name, Revision: d.Revision, Records: len(d.Records), Left: left}
			if !left {
				for _, r := range dnsrecords.Resolve(d.Records, nodes) {
					if r.Unresolved != "" {
						row.Unresolved++
					}
				}
			}
			v.Summary = append(v.Summary, row)
		}
		slices.SortFunc(v.Summary, func(a, b control.DNSRecordsSummary) int { return strings.Compare(a.Domain, b.Domain) })
		return v, nil
	}
	if !w.dnsRecordsReader(user, domain) {
		return DNSRecordsRead{}, fail(m, CodeDenied, "")
	}
	d, ok := book.Docs[domain]
	if !ok {
		return v, nil
	}
	if d.Left(t) {
		if !admin {
			return DNSRecordsRead{Schema: 1, BookRoot: v.BookRoot, Left: true}, nil
		}
		v.Doc, v.Left = &d, true
		return v, nil
	}
	v.Doc, v.Slots = &d, dnsrecords.Resolve(d.Records, nodes)
	return v, nil
}

func (c *fakeConn) PlanDNSRecords(ctx context.Context, action string, change control.DNSRecordsChange, expected uint64) (DNSRecordsPlan, error) {
	const m = "dns-records-plan"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return DNSRecordsPlan{}, err
	}
	defer c.unlock()
	w := c.f.w
	if _, ok := fakeDNSOps[action]; !ok && action != ActionDNSRecordsClear {
		return DNSRecordsPlan{}, fail(m, CodeInvalid, "action")
	}
	if !w.dnsRecordsWriter(user, change.Domain) {
		return DNSRecordsPlan{}, fail(m, CodeDenied, "")
	}
	next, err := w.planDNSRecords(action, change, expected, w.admin(user))
	var e *dnsrecords.Error
	if errors.As(err, &e) {
		return DNSRecordsPlan{Code: e.Code, At: e.At, Why: e.Why}, nil
	}
	if err != nil {
		return DNSRecordsPlan{}, fail(m, CodeInvalid, err.Error())
	}
	return DNSRecordsPlan{Revision: next.Docs[change.Domain].Revision}, nil
}

func (c *fakeConn) applyDNSRecords(op UserOperation, actor string) error {
	w := c.f.w
	var v control.DNSRecordsChange
	if decodePayload(op.Change.Payload, &v) != nil {
		return errors.New("payload")
	}
	if !w.dnsRecordsWriter(actor, v.Domain) {
		return errForbidden
	}
	next, err := w.planDNSRecords(op.Change.Action, v, op.Change.Expected, w.admin(actor))
	if err != nil {
		return errCAS
	}
	w.dnsRecords = next
	return nil
}
