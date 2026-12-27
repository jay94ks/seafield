// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/web/dns"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Publishing domain records (71-domain-records.md "게시"): the web puts the
// records sfcd keeps at the domain's DNS provider. Each watcher round reads
// the documents (one read each, SourceNode slots resolved by sfcd) and
// publishes a domain again when what it asks for changed since the last
// publication (a record edit, or a node's external addresses), when the
// last try failed, or every dnsPublishRecheck to put back values changed at
// the provider. A write through this web publishes right after it applies.
// Only the (name, type) the records name are touched; a record whose slots
// are all unresolved keeps what was last put.

const (
	dnsPublishRecheck = 30 * time.Minute
	dnsPublishRetry   = 5 * time.Minute
)

type dnsPublishState struct {
	mu   sync.Mutex
	lock map[string]*sync.Mutex
}

// domainLock is the domain's run lock: one run at a time per domain, and
// a later run waits so it reads what the earlier one left.
func (st *dnsPublishState) domainLock(domain string) *sync.Mutex {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.lock == nil {
		st.lock = map[string]*sync.Mutex{}
	}
	l := st.lock[domain]
	if l == nil {
		l = &sync.Mutex{}
		st.lock[domain] = l
	}
	return l
}

// dnsRecordType is the RRSet type of a record kind.
func dnsRecordType(kind string) string {
	switch kind {
	case dnsrecords.KindHostV4:
		return "A"
	case dnsrecords.KindHostV6:
		return "AAAA"
	case dnsrecords.KindCNAME:
		return "CNAME"
	case dnsrecords.KindTXT:
		return "TXT"
	case dnsrecords.KindMX:
		return "MX"
	}
	return ""
}

// recordKind is the kind of an RRSet type (import), "" for others.
func recordKind(typ string) string {
	switch strings.ToUpper(typ) {
	case "A":
		return dnsrecords.KindHostV4
	case "AAAA":
		return dnsrecords.KindHostV6
	case "CNAME":
		return dnsrecords.KindCNAME
	case "TXT":
		return dnsrecords.KindTXT
	case "MX":
		return dnsrecords.KindMX
	}
	return ""
}

// desiredRecord is one record's wanted RRSet (Set nil: every slot is
// unresolved, keep what was put).
type desiredRecord struct {
	ID       string
	Set      *dns.RRSet
	Warnings []string
}

// desiredRecords: each record's RRSet from the resolved slots. Host names
// are written fully qualified (a trailing dot), values sorted, repeats
// dropped. TTL is the record's.
func desiredRecords(v sfc.DNSRecordsRead) []desiredRecord {
	var out []desiredRecord
	if v.Doc == nil || v.Left {
		return nil
	}
	for _, rec := range v.Doc.Records {
		d := desiredRecord{ID: rec.ID}
		typ := dnsRecordType(rec.Kind)
		set := dns.RRSet{Name: rec.Name, Type: typ, TTL: int(rec.TTL)}
		seen := map[string]bool{}
		unresolved := 0
		for _, sl := range rec.Slots {
			res := v.Slots[rec.ID+"/"+sl.ID]
			if res.Unresolved != "" || len(res.Resolved) == 0 {
				unresolved++
				continue
			}
			for _, val := range res.Resolved {
				r := dns.Record{Content: val}
				switch rec.Kind {
				case dnsrecords.KindCNAME:
					r.Content = val + "."
				case dnsrecords.KindMX:
					r.Content = val + "."
					if sl.Priority != nil {
						r.Priority = int(*sl.Priority)
					}
				case dnsrecords.KindTXT:
					if len(val) > 255 {
						d.Warnings = append(d.Warnings, "txt-split")
					}
				}
				k := itoa(r.Priority) + " " + r.Content
				if seen[k] {
					continue
				}
				seen[k] = true
				set.Records = append(set.Records, r)
			}
		}
		slices.SortFunc(set.Records, func(a, b dns.Record) int {
			if a.Priority != b.Priority {
				return a.Priority - b.Priority
			}
			return strings.Compare(a.Content, b.Content)
		})
		if unresolved > 0 && len(set.Records) > 0 {
			d.Warnings = append(d.Warnings, "some-unresolved")
		}
		if len(set.Records) > 0 {
			d.Set = &set
		} else {
			d.Warnings = append(d.Warnings, "all-unresolved-kept")
		}
		d.Warnings = slices.Compact(d.Warnings)
		out = append(out, d)
	}
	return out
}

func desiredFingerprint(ds []desiredRecord) string {
	raw, _ := json.Marshal(ds)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:12])
}

func publishedValues(set *dns.RRSet) []string {
	out := []string{}
	for _, r := range set.Records {
		if set.Type == "MX" || r.Priority != 0 {
			out = append(out, itoa(r.Priority)+" "+r.Content)
			continue
		}
		out = append(out, r.Content)
	}
	return out
}

// clusterRecordsPoll is the watcher round's part: publish every domain
// whose records ask for something new, failed last time, or are due for
// a recheck.
func (s *Server) clusterRecordsPoll(ctx context.Context, ws *webSession) {
	var list sfc.DNSRecordsRead
	if err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		list, err = c.DNSRecords(ctx, "")
		return err
	}); err != nil {
		var se *sfc.Error
		if !errors.As(err, &se) || se.Code != sfc.CodeUnsupported {
			s.log.Warn("domain records: list", "err", err)
		}
		return
	}
	seen := map[string]bool{}
	for _, row := range list.Summary {
		seen[row.Domain] = true
		if row.Left || ctx.Err() != nil {
			continue
		}
		s.publishDomain(ctx, ws, nil, row.Domain, false)
	}
	// A domain whose last record was removed has no document any more:
	// take what was put away once.
	pubs, err := s.opt.Store.ListDNSPublish()
	if err != nil {
		return
	}
	for _, p := range pubs {
		if !seen[p.Domain] && len(p.Records) > 0 && ctx.Err() == nil {
			s.publishDomain(ctx, ws, nil, p.Domain, false)
		}
	}
}

// publishSoon publishes one domain in the background as the watcher's
// session, right after a write through this web.
// Only the writer publishes; elsewhere the writer's watch picks the change up.
func (s *Server) publishSoon(domain string) {
	turn, release, ok := s.automatic()
	if !ok {
		return
	}
	go func() {
		defer release()
		ctx, cancel := context.WithTimeout(turn, time.Minute)
		defer cancel()
		ws, err := s.watchSession(ctx)
		if err != nil {
			return
		}
		s.publishDomain(ctx, ws, nil, domain, false)
	}()
}

// publishDomain reads the domain's records as ws and puts them at its
// provider when needed (force: compare with the provider now). The token
// is lent to who, the person who asked; nil (the watcher) is unattended.
func (s *Server) publishDomain(ctx context.Context, ws, who *webSession, domain string, force bool) {
	l := s.dnsPublish.domainLock(domain)
	l.Lock()
	defer l.Unlock()

	var v sfc.DNSRecordsRead
	if err := ws.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		v, err = c.DNSRecords(ctx, domain)
		return err
	}); err != nil {
		s.log.Warn("domain records: read", "domain", domain, "err", err)
		return
	}
	prev, err := s.opt.Store.GetDNSPublish(domain)
	if errors.Is(err, store.ErrNotFound) {
		prev, err = &store.DNSPublish{Domain: domain}, nil
	}
	if err != nil {
		return
	}
	if v.Left || v.Doc == nil && len(prev.Records) == 0 {
		return
	}
	want := desiredRecords(v)
	fp := desiredFingerprint(want)
	now := s.now()
	next := &store.DNSPublish{Domain: domain, Desired: fp, Records: map[string]*store.DNSPublishedRecord{}, SyncedAt: prev.SyncedAt, CheckedAt: prev.CheckedAt}
	if v.Doc != nil {
		next.Tenant = v.Doc.Owner.Tenant
	}
	due := force || fp != prev.Desired || prev.State == "pending" ||
		prev.State == "failed" && now.Sub(prev.CheckedAt) >= dnsPublishRetry ||
		now.Sub(prev.CheckedAt) >= dnsPublishRecheck
	if !due {
		return
	}
	d, err := s.opt.Store.GetDNSDomain(domain)
	if errors.Is(err, store.ErrNotFound) {
		// Recorded only: no provider is connected to this domain.
		next.State, next.CheckedAt = "no-provider", now
		for _, w := range want {
			next.Records[w.ID] = &store.DNSPublishedRecord{State: "no-provider", Warnings: w.Warnings}
		}
		s.putPublish(prev, next)
		return
	}
	if err != nil {
		return
	}
	next.Provider = d.Provider
	fail := func(code string) {
		next.State, next.Error, next.CheckedAt, next.Desired = "failed", code, now, prev.Desired
		for id, r := range prev.Records {
			c := *r
			c.State = "failed"
			next.Records[id] = &c
		}
		s.putPublish(prev, next)
	}
	p, err := s.dnsRow(d.Provider)
	if err != nil {
		fail("no-provider")
		return
	}
	prov, err := s.openDNS(ctx, who, "", p, "dns-change")
	if err != nil {
		code := "provider"
		if errors.Is(err, errProviderMissing) {
			code = "no-provider"
		}
		fail(code)
		return
	}
	z, err := prov.GetZone(ctx, domain)
	if err != nil {
		fail(string(dns.KindOf(err)))
		return
	}
	minTTL := prov.Capabilities().MinTTL
	var cs dns.ChangeSet
	wantKeys := map[string]bool{}
	for _, w := range want {
		pr := &store.DNSPublishedRecord{State: "in-sync", Warnings: w.Warnings}
		if w.Set == nil {
			// keep what was put before, if anything
			if old := prev.Records[w.ID]; old != nil && old.Name != "" {
				pr.Name, pr.Type, pr.TTL, pr.Values = old.Name, old.Type, old.TTL, old.Values
				wantKeys[dns.Key{Name: old.Name, Type: old.Type}.String()] = true
			}
			pr.State = "kept"
			next.Records[w.ID] = pr
			continue
		}
		set := *w.Set
		if minTTL > 0 && set.TTL < minTTL {
			set.TTL = minTTL
			pr.Warnings = append(pr.Warnings, "ttl-raised")
		}
		pr.Name, pr.Type, pr.TTL, pr.Values = set.Name, set.Type, set.TTL, publishedValues(&set)
		wantKeys[set.Key().String()] = true
		if dns.Fingerprint(z.Find(set.Key())) != dns.Fingerprint(&set) {
			cs.Upsert = append(cs.Upsert, set)
		}
		next.Records[w.ID] = pr
	}
	// RRSets this web put for records that are gone or renamed.
	for _, old := range prev.Records {
		k := dns.Key{Name: old.Name, Type: old.Type}
		if old.Name == "" || wantKeys[k.String()] || z.Find(k) == nil || slices.Contains(cs.Delete, k) {
			continue
		}
		cs.Delete = append(cs.Delete, k)
	}
	next.State, next.CheckedAt = "in-sync", now
	if len(cs.Upsert) == 0 && len(cs.Delete) == 0 {
		s.finishPublish(prev, next)
		return
	}
	h := &store.DNSHistory{ID: newOpID(), Domain: domain, At: now, User: ws.user.ID, Username: ws.user.Username, Tenant: next.Tenant, Result: "unknown", Digest: "cluster-records:" + fp}
	for i := range cs.Upsert {
		h.Changes = append(h.Changes, store.DNSChange{Name: cs.Upsert[i].Name, Type: cs.Upsert[i].Type, Before: mustJSON(z.Find(cs.Upsert[i].Key())), After: mustJSON(&cs.Upsert[i])})
	}
	for _, k := range cs.Delete {
		h.Changes = append(h.Changes, store.DNSChange{Name: k.Name, Type: k.Type, Before: mustJSON(z.Find(k)), After: mustJSON(nil)})
	}
	if err := s.opt.Store.PutDNSHistory(h); err != nil {
		return
	}
	if _, err := prov.Apply(ctx, domain, cs); err != nil {
		h.Result, h.Error = "failed", string(dns.KindOf(err))
		if dns.KindOf(err) == dns.Unavailable {
			h.Result = "unknown"
		}
		_ = s.opt.Store.PutDNSHistory(h)
		fail(h.Error)
		return
	}
	h.Result = "applied"
	_ = s.opt.Store.PutDNSHistory(h)
	var set []*store.DNSManaged
	var remove [][2]string
	for i := range cs.Upsert {
		set = append(set, &store.DNSManaged{Domain: domain, Name: cs.Upsert[i].Name, Type: cs.Upsert[i].Type, Tenant: next.Tenant, By: ws.user.Username, Fingerprint: dns.Fingerprint(&cs.Upsert[i]), At: now})
	}
	for _, k := range cs.Delete {
		remove = append(remove, [2]string{k.Name, k.Type})
	}
	_ = s.opt.Store.ApplyDNSManaged(domain, set, remove)
	next.SyncedAt = now
	s.finishPublish(prev, next)
}

// finishPublish settles the domain state from its records (worst first).
func (s *Server) finishPublish(prev, next *store.DNSPublish) {
	for _, r := range next.Records {
		if r.State == "kept" && next.State == "in-sync" {
			next.State = "kept"
		}
	}
	if next.SyncedAt.IsZero() {
		next.SyncedAt = next.CheckedAt
	}
	s.putPublish(prev, next)
}

func (s *Server) putPublish(prev, next *store.DNSPublish) {
	_ = prev
	if err := s.opt.Store.PutDNSPublish(next); err != nil {
		s.log.Warn("domain records: publish state", "domain", next.Domain, "err", err)
	}
}
