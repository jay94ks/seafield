// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/web/dns"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Domain records (docs/reference/web-api/71-domain-records.md, sfcd
// devel/design/dns-records.md): what records a domain should have,
// Domain → Record → Slot, kept by sfcd. A slot is a value written by hand
// (manual) or a node whose external addresses it follows (sourceNode,
// system administrators only). Every write is one delta with the document
// revision as expected; it is planned first so a refusal carries its
// DNS_* code and nothing is signed.

// clusterRecordsDomain is the {domain} path value as sfcd keys it.
func clusterRecordsDomain(r *http.Request) (string, bool) {
	d := strings.TrimSuffix(strings.ToLower(r.PathValue("domain")), ".")
	return d, d != "" && len(d) <= 253 && !strings.ContainsAny(d, "/* \t")
}

type clusterRecordsSummaryRow struct {
	Domain     string `json:"domain"`
	Revision   uint64 `json:"revision"`
	Records    int    `json:"records"`
	Unresolved int    `json:"unresolved,omitempty"`
	Left       bool   `json:"left,omitempty"`
}

// GET /dns/cluster-records → {items:[{domain, revision, records,
// unresolved?, left?}], bookRoot}: the documents the session may read.
func (s *Server) handleClusterRecordsList(w http.ResponseWriter, r *http.Request, ws *webSession) {
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (map[string]any, error) {
		v, err := c.DNSRecords(ctx, "")
		if err != nil {
			return nil, err
		}
		items := []clusterRecordsSummaryRow{}
		for _, row := range v.Summary {
			items = append(items, clusterRecordsSummaryRow{Domain: row.Domain, Revision: row.Revision, Records: row.Records, Unresolved: row.Unresolved, Left: row.Left})
		}
		return map[string]any{"items": items, "bookRoot": v.BookRoot}, nil
	})
}

type clusterSlotView struct {
	ID         string   `json:"id"`
	Manual     bool     `json:"manual"`
	SourceText *string  `json:"sourceText,omitempty"`
	SourceNode *string  `json:"sourceNode,omitempty"`
	Priority   *uint16  `json:"priority,omitempty"`
	Resolved   []string `json:"resolved"`
	Unresolved string   `json:"unresolved,omitempty"`
}

type clusterRecordView struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	Kind    string             `json:"kind"`
	TTL     uint32             `json:"ttl"`
	Slots   []clusterSlotView  `json:"slots"`
	Publish *recordPublishView `json:"publish,omitempty"`
}

type recordPublishView struct {
	State    string   `json:"state"`
	TTL      int      `json:"ttl,omitempty"`
	Values   []string `json:"values,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	Error    string   `json:"error,omitempty"`
}

type domainPublishView struct {
	State    string `json:"state"`
	Provider string `json:"provider,omitempty"`
	SyncedAt int64  `json:"syncedAt,omitempty"`
	Error    string `json:"error,omitempty"`
}

type unmanagedSet struct {
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	TTL    int      `json:"ttl"`
	Values []string `json:"values"`
}

type nodeChoice struct {
	Node string   `json:"node"`
	V4   []string `json:"v4"`
	V6   []string `json:"v6"`
}

type clusterRecordsView struct {
	Domain      string              `json:"domain"`
	Revision    uint64              `json:"revision"`
	Left        bool                `json:"left,omitempty"`
	Owner       *ownerView          `json:"owner,omitempty"`
	Records     []clusterRecordView `json:"records"`
	Publish     *domainPublishView  `json:"publish,omitempty"`
	Unmanaged   []unmanagedSet      `json:"unmanaged"`
	NodeChoices []nodeChoice        `json:"nodeChoices,omitempty"`
	BookRoot    uint64              `json:"bookRoot"`
}

type ownerView struct {
	Kind   string `json:"kind"`
	Tenant string `json:"tenant,omitempty"`
}

func clusterRecordsOf(domain string, v sfc.DNSRecordsRead) clusterRecordsView {
	out := clusterRecordsView{Domain: domain, Left: v.Left, Records: []clusterRecordView{}, Unmanaged: []unmanagedSet{}, BookRoot: v.BookRoot}
	if v.Doc == nil {
		return out
	}
	out.Revision = v.Doc.Revision
	out.Owner = &ownerView{Kind: string(v.Doc.Owner.Kind), Tenant: v.Doc.Owner.Tenant}
	for _, rec := range v.Doc.Records {
		rv := clusterRecordView{ID: rec.ID, Name: rec.Name, Kind: rec.Kind, TTL: rec.TTL, Slots: []clusterSlotView{}}
		for _, sl := range rec.Slots {
			res := v.Slots[rec.ID+"/"+sl.ID]
			sv := clusterSlotView{ID: sl.ID, Manual: sl.Manual, SourceText: sl.SourceText, SourceNode: sl.SourceNode, Priority: sl.Priority, Resolved: res.Resolved, Unresolved: res.Unresolved}
			if sv.Resolved == nil {
				sv.Resolved = []string{}
			}
			rv.Slots = append(rv.Slots, sv)
		}
		out.Records = append(out.Records, rv)
	}
	return out
}

// nodeChoices: every member with its external addresses as sfcd resolves
// a SourceNode slot (the cluster gateway record while its external gateway
// is on; none for a node set up by node.yaml only), node order. A member
// without addresses is listed with empty lists so the screen can say why.
func nodeChoices(ctx context.Context, c sfc.Conn) ([]nodeChoice, error) {
	var ids []string
	err := eachMember(ctx, c, func(m memberView, _ sfc.MembersPage) bool {
		if m.Phase != sfc.NodePhasePending && m.Phase != sfc.NodePhaseRemoved {
			ids = append(ids, m.ID)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(ids)
	out := []nodeChoice{}
	for _, id := range ids {
		ch := nodeChoice{Node: id, V4: []string{}, V6: []string{}}
		if v, err := nodeGateways(ctx, c, id); err == nil && v.Source == "cluster" && v.Configuration.External.Enabled {
			ch.V4 = append(ch.V4, dnsrecords.FamilyAddresses(v.Configuration.External.Addresses, 4)...)
			ch.V6 = append(ch.V6, dnsrecords.FamilyAddresses(v.Configuration.External.Addresses, 6)...)
		}
		out = append(out, ch)
	}
	return out, nil
}

// GET /dns/domains/{domain}/cluster-records → clusterRecordsView: the
// document (revision 0 and no records before the first write), each
// slot's resolved values, and for a system administrator nodeChoices. A
// document that left its domain is {domain, left:true} for a tenant.
func (s *Server) handleClusterRecords(w http.ResponseWriter, r *http.Request, ws *webSession) {
	domain, ok := clusterRecordsDomain(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad-request", "domain: a domain name")
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (clusterRecordsView, error) {
		v, err := c.DNSRecords(ctx, domain)
		if err != nil {
			return clusterRecordsView{}, err
		}
		out := clusterRecordsOf(domain, v)
		if !v.Left {
			s.withPublish(ctx, ws, c, &out)
		}
		if ws.user.SystemAdmin {
			if out.NodeChoices, err = nodeChoices(ctx, c); err != nil {
				return clusterRecordsView{}, err
			}
		}
		return out, nil
	})
}

type clusterRecordsReq struct {
	OpID     string             `json:"opId,omitempty"`
	Op       string             `json:"op"`
	Expected uint64             `json:"expected,omitempty"`
	Record   *dnsrecords.Record `json:"record,omitempty"`
	RecordID string             `json:"recordId,omitempty"`
	Slot     *dnsrecords.Slot   `json:"slot,omitempty"`
	SlotID   string             `json:"slotId,omitempty"`
}

var clusterRecordsActions = map[string]string{
	"record-add":    sfc.ActionDNSRecordAdd,
	"record-set":    sfc.ActionDNSRecordSet,
	"record-remove": sfc.ActionDNSRecordRemove,
	"slot-add":      sfc.ActionDNSSlotAdd,
	"slot-set":      sfc.ActionDNSSlotSet,
	"slot-remove":   sfc.ActionDNSSlotRemove,
	"clear":         sfc.ActionDNSRecordsClear,
}

// clusterRecordsChange builds one request's action, change and expected
// (0 takes the document's current revision).
func clusterRecordsChange(ctx context.Context, c sfc.Conn, domain string, req clusterRecordsReq) (string, control.DNSRecordsChange, uint64, error) {
	action, ok := clusterRecordsActions[req.Op]
	if !ok {
		return "", control.DNSRecordsChange{}, 0, &httpErr{http.StatusBadRequest, "bad-request", "op: record-add, record-set, record-remove, slot-add, slot-set, slot-remove or clear"}
	}
	expected := req.Expected
	if expected == 0 {
		v, err := c.DNSRecords(ctx, domain)
		if err != nil {
			return "", control.DNSRecordsChange{}, 0, err
		}
		if v.Doc != nil {
			expected = v.Doc.Revision
		}
	}
	return action, control.DNSRecordsChange{Domain: domain, Record: req.Record, RecordID: req.RecordID, Slot: req.Slot, SlotID: req.SlotID}, expected, nil
}

// clusterRecordsRefused is a DNS_* refusal as an HTTP error.
func clusterRecordsRefused(p sfc.DNSRecordsPlan) error {
	status := http.StatusUnprocessableEntity
	switch p.Code {
	case dnsrecords.CodeStale:
		status = http.StatusConflict
	case dnsrecords.CodeDomainUnknown, dnsrecords.CodeRecordUnknown, dnsrecords.CodeSlotUnknown:
		status = http.StatusNotFound
	case dnsrecords.CodeSourceNodeAdmin:
		status = http.StatusForbidden
	}
	msg := p.Why
	if p.At != "" {
		msg = p.At + ": " + p.Why
	}
	return &httpErr{status, p.Code, msg}
}

type clusterRecordsPlanView struct {
	Revision uint64 `json:"revision,omitempty"`
	Code     string `json:"code,omitempty"`
	At       string `json:"at,omitempty"`
	Why      string `json:"why,omitempty"`
}

// POST /dns/domains/{domain}/cluster-records/plan {op, expected?, record?,
// recordId?, slot?, slotId?} → {revision} or {code, at, why}.
func (s *Server) handleClusterRecordsPlan(w http.ResponseWriter, r *http.Request, ws *webSession) {
	domain, ok := clusterRecordsDomain(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad-request", "domain: a domain name")
		return
	}
	var req clusterRecordsReq
	if !readJSON(w, r, &req) {
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (clusterRecordsPlanView, error) {
		action, ch, expected, err := clusterRecordsChange(ctx, c, domain, req)
		if err != nil {
			return clusterRecordsPlanView{}, err
		}
		p, err := c.PlanDNSRecords(ctx, action, ch, expected)
		if err != nil {
			return clusterRecordsPlanView{}, err
		}
		return clusterRecordsPlanView{Revision: p.Revision, Code: p.Code, At: p.At, Why: p.Why}, nil
	})
}

// PATCH /dns/domains/{domain}/cluster-records {opId, op, expected?,
// record?, recordId?, slot?, slotId?} → {op}: one delta, planned first.
func (s *Server) handleClusterRecordsChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	domain, ok := clusterRecordsDomain(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad-request", "domain: a domain name")
		return
	}
	var req clusterRecordsReq
	if !readJSON(w, r, &req) {
		return
	}
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		action, ch, expected, err := clusterRecordsChange(ctx, c, domain, req)
		if err != nil {
			return "", nil, 0, "", err
		}
		p, err := c.PlanDNSRecords(ctx, action, ch, expected)
		if err != nil {
			return "", nil, 0, "", err
		}
		if p.Code != "" {
			return "", nil, 0, "", clusterRecordsRefused(p)
		}
		return action, ch, expected, "dns-records/" + domain, nil
	}, nil, func(o *store.Op) map[string]any {
		if o.State == store.OpApplied {
			s.publishSoon(domain)
		}
		return nil
	})
}

// withPublish adds the publication state and, when a provider is
// connected to the domain, the provider's RRSets no record names.
func (s *Server) withPublish(ctx context.Context, ws *webSession, c sfc.Conn, out *clusterRecordsView) {
	// What this server last did at the provider says nothing while another
	// one writes: no state is shown then.
	writes := s.isWriter()
	p, err := s.opt.Store.GetDNSPublish(out.Domain)
	if err == nil && writes {
		out.Publish = &domainPublishView{State: p.State, Provider: p.Provider, Error: p.Error}
		if !p.SyncedAt.IsZero() {
			out.Publish.SyncedAt = p.SyncedAt.Unix()
		}
		for i := range out.Records {
			if r := p.Records[out.Records[i].ID]; r != nil {
				out.Records[i].Publish = &recordPublishView{State: r.State, TTL: r.TTL, Values: r.Values, Warnings: r.Warnings, Error: r.Error}
			} else if p.State != "no-provider" {
				out.Records[i].Publish = &recordPublishView{State: "pending"}
			}
		}
	}
	d, err := s.opt.Store.GetDNSDomain(out.Domain)
	if err != nil {
		if out.Publish == nil && len(out.Records) > 0 {
			out.Publish = &domainPublishView{State: "no-provider"}
		}
		return
	}
	if out.Publish == nil && len(out.Records) > 0 && writes {
		out.Publish = &domainPublishView{State: "pending", Provider: d.Provider}
	}
	row, err := s.dnsRow(d.Provider)
	if err != nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	prov, err := s.openDNS(pctx, ws, s.recordsLoanTenant(pctx, ws, c, out.Domain), row, "dns-read")
	if err != nil {
		return
	}
	z, err := prov.GetZone(pctx, out.Domain)
	if err != nil {
		if out.Publish != nil {
			out.Publish.Error = string(dns.KindOf(err))
		}
		return
	}
	managed := map[string]bool{}
	for _, r := range out.Records {
		managed[r.Name+"|"+dnsRecordType(r.Kind)] = true
	}
	for _, set := range z.Sets {
		if managed[set.Key().String()] {
			continue
		}
		out.Unmanaged = append(out.Unmanaged, unmanagedSet{Name: set.Name, Type: set.Type, TTL: set.TTL, Values: publishedValues(&set)})
	}
}

// recordIDFor is the record ID rule (71-domain-records.md "ID 규칙"):
// name part + kind part, cut to 32 bytes, -2, -3, … when taken.
func recordIDFor(name, kind string, taken func(string) bool) string {
	part := map[string]string{dnsrecords.KindHostV4: "a", dnsrecords.KindHostV6: "aaaa", dnsrecords.KindCNAME: "cname", dnsrecords.KindTXT: "txt", dnsrecords.KindMX: "mx"}[kind]
	var base string
	switch name {
	case "@":
		base = "apex"
	default:
		var b strings.Builder
		dash := true
		for i, label := range strings.Split(strings.ToLower(name), ".") {
			if i == 0 && label == "*" {
				label = "wildcard"
			}
			for _, c := range label + "." {
				if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
					b.WriteRune(c)
					dash = false
				} else if !dash {
					b.WriteByte('-')
					dash = true
				}
			}
		}
		base = strings.Trim(b.String(), "-")
		if base == "" {
			base = "name"
		}
	}
	id := func(suffix string) string {
		tail := "-" + part + suffix
		b := base
		if len(b)+len(tail) > 32 {
			b = strings.TrimRight(b[:32-len(tail)], "-")
		}
		return b + tail
	}
	out := id("")
	for n := 2; taken(out); n++ {
		out = id("-" + itoa(n))
	}
	return out
}

// POST /dns/domains/{domain}/cluster-records/import {opId, expected?,
// name, type, recordId?, ttl?} → {op, warnings?}: one RRSet of the
// provider, read again now, becomes a record of manual slots.
func (s *Server) handleClusterRecordsImport(w http.ResponseWriter, r *http.Request, ws *webSession) {
	domain, ok := clusterRecordsDomain(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad-request", "domain: a domain name")
		return
	}
	var req struct {
		OpID     string `json:"opId"`
		Expected uint64 `json:"expected,omitempty"`
		Name     string `json:"name"`
		Type     string `json:"type"`
		RecordID string `json:"recordId,omitempty"`
		TTL      uint32 `json:"ttl,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	kind := recordKind(req.Type)
	if kind == "" {
		writeError(w, http.StatusUnprocessableEntity, "unsupported-type", "type: A, AAAA, CNAME, TXT or MX")
		return
	}
	var warnings []string
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		d, err := s.opt.Store.GetDNSDomain(domain)
		if err != nil {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "no-provider", "no DNS provider is attached to this domain"}
		}
		row, err := s.dnsRow(d.Provider)
		if err != nil {
			return "", nil, 0, "", &httpErr{http.StatusConflict, "no-provider", "no DNS provider is attached to this domain"}
		}
		prov, err := s.openDNS(ctx, ws, s.recordsLoanTenant(ctx, ws, c, domain), row, "dns-read")
		if err != nil {
			return "", nil, 0, "", providerKeyHTTPError(err)
		}
		z, err := prov.GetZone(ctx, domain)
		if err != nil {
			return "", nil, 0, "", &httpErr{http.StatusBadGateway, string(dns.KindOf(err)), "the DNS provider could not be read"}
		}
		set := z.Find(dns.Key{Name: req.Name, Type: strings.ToUpper(req.Type)})
		if set == nil || len(set.Records) == 0 {
			return "", nil, 0, "", &httpErr{http.StatusNotFound, "not-found", "no such record set at the provider"}
		}
		cur, err := c.DNSRecords(ctx, domain)
		if err != nil {
			return "", nil, 0, "", err
		}
		taken := func(id string) bool {
			if cur.Doc == nil {
				return false
			}
			return slices.ContainsFunc(cur.Doc.Records, func(x dnsrecords.Record) bool { return x.ID == id })
		}
		rec := dnsrecords.Record{ID: req.RecordID, Name: set.Name, Kind: kind, TTL: req.TTL}
		if rec.ID == "" {
			rec.ID = recordIDFor(set.Name, kind, taken)
		}
		if rec.TTL == 0 {
			ttl := min(max(set.TTL, dnsrecords.MinTTL), dnsrecords.MaxTTL)
			if ttl != set.TTL {
				warnings = append(warnings, "ttl-clamped")
			}
			rec.TTL = uint32(ttl)
		}
		for i, v := range set.Records {
			text := v.Content
			if kind == dnsrecords.KindCNAME || kind == dnsrecords.KindMX {
				text = strings.TrimSuffix(strings.ToLower(text), ".")
			}
			sl := dnsrecords.Slot{ID: "s" + itoa(i+1), Manual: true, SourceText: &text}
			if kind == dnsrecords.KindMX {
				pr := uint16(v.Priority)
				sl.Priority = &pr
			}
			rec.Slots = append(rec.Slots, sl)
		}
		expected := req.Expected
		if expected == 0 && cur.Doc != nil {
			expected = cur.Doc.Revision
		}
		ch := control.DNSRecordsChange{Domain: domain, Record: &rec}
		p, err := c.PlanDNSRecords(ctx, sfc.ActionDNSRecordAdd, ch, expected)
		if err != nil {
			return "", nil, 0, "", err
		}
		if p.Code != "" {
			return "", nil, 0, "", clusterRecordsRefused(p)
		}
		return sfc.ActionDNSRecordAdd, ch, expected, "dns-records/" + domain, nil
	}, nil, func(o *store.Op) map[string]any {
		if o.State == store.OpApplied {
			s.publishSoon(domain)
		}
		if len(warnings) > 0 {
			return map[string]any{"warnings": warnings}
		}
		return nil
	})
}

// POST /dns/domains/{domain}/cluster-records/sync → {publish}: compare
// with the provider now and put the records back (system administrator).
func (s *Server) handleClusterRecordsSync(w http.ResponseWriter, r *http.Request, ws *webSession) {
	domain, ok := clusterRecordsDomain(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad-request", "domain: a domain name")
		return
	}
	if !ws.user.SystemAdmin {
		writeError(w, http.StatusForbidden, "denied", "system administrators only")
		return
	}
	if !s.isWriter() {
		writeError(w, http.StatusServiceUnavailable, "not-writer", store.ErrNotWriter.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	s.publishDomain(ctx, ws, ws, domain, true)
	p, err := s.opt.Store.GetDNSPublish(domain)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"publish": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"publish": domainPublishView{State: p.State, Provider: p.Provider, SyncedAt: p.SyncedAt.Unix(), Error: p.Error}})
}
