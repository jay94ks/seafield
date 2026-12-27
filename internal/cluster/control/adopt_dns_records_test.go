// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

func recordsAdoption(t *testing.T, domain string, records dnsrecords.Records, rev uint64, replaces string) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(DNSRecordsAdoption{Domain: domain, Records: records})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "dns-records", OldID: domain, OldRevision: rev, BundleID: "bundle-1", Replaces: replaces, Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func recordsRemoval(domain string, rev uint64, replaces string) exportbundle.Adoption {
	a := exportbundle.Adoption{Kind: "dns-records", OldID: domain, OldRevision: rev, BundleID: "bundle-2", Replaces: replaces}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func recordsRefusal(t *testing.T, f *nodeStorageFixture, a exportbundle.Adoption, want string) {
	t.Helper()
	if _, res := f.try("admin", AdoptDNSRecordsAction, 0, a); res.Code != state.NotMet || !strings.Contains(res.Reason, want) {
		t.Fatalf("%s: %v %q, want a refusal naming %q", a.OldID, res.Code, res.Reason, want)
	}
}

func hostRecords(addrs ...string) dnsrecords.Records {
	var out dnsrecords.Records
	for i, a := range addrs {
		r := dnsHost(fmt.Sprintf("web%d", i), a)
		if i > 0 {
			r.Name = fmt.Sprintf("w%d", i)
		}
		out = append(out, *r)
	}
	return out
}

// adopt-dns-records replaces a domain's document through the ordinary record
// rules, needs the domain in the ingress tree, keeps the provenance beside the
// book, and answers a second import like every setting.
func TestAdoptDNSRecords(t *testing.T) {
	f := newNodeStorageFixture(t)
	first := recordsAdoption(t, "shop.example", hostRecords("203.0.113.1"), 3, "")
	recordsRefusal(t, f, first, "is not adopted yet")
	treeDomain(t, f, "shop.example", "")
	f.apply("admin", AdoptDNSRecordsAction, 0, first, state.Applied)
	book, err := f.p.DNSRecords(f.s)
	doc := book.Docs["shop.example"]
	if err != nil || len(doc.Records) != 1 || doc.Records[0].ID != "web0" || doc.Revision != book.Revision {
		t.Fatalf("adopted document: %+v %v", doc, err)
	}
	if items, err := f.p.Adopted(f.s, "dns-records"); err != nil || items["shop.example"] != (AdoptedItem{Digest: first.Digest, NewID: "shop.example"}) {
		t.Fatalf("adopted list: %v %v", items, err)
	}
	recordsRefusal(t, f, first, "already adopted")
	recordsRefusal(t, f, recordsAdoption(t, "shop.example", hostRecords("203.0.113.1"), 4, first.Digest), "already has these records")

	second := recordsAdoption(t, "shop.example", hostRecords("203.0.113.1", "203.0.113.2"), 5, first.Digest)
	recordsRefusal(t, f, recordsAdoption(t, "shop.example", hostRecords("203.0.113.9"), 5, ""), "does not replace the adoption recorded")
	recordsRefusal(t, f, recordsAdoption(t, "shop.example", hostRecords("203.0.113.9"), 2, first.Digest), "older")
	f.apply("admin", AdoptDNSRecordsAction, 0, second, state.Applied)
	if book, _ = f.p.DNSRecords(f.s); len(book.Docs["shop.example"].Records) != 2 {
		t.Fatalf("replaced document: %+v", book.Docs["shop.example"])
	}

	// A slot that names a node this cluster does not have yet is refused by name.
	nodeSlot := dnsrecords.Records{{ID: "edge", Name: "@", Kind: dnsrecords.KindHostV4, Slots: []dnsrecords.Slot{{ID: "a", SourceNode: dnsText("jay9")}}}}
	treeDomain(t, f, "team.example", "")
	recordsRefusal(t, f, recordsAdoption(t, "team.example", nodeSlot, 1, ""), "node jay9")

	// A change here: the next item over it is a change somebody made.
	extra := dnsHost("extra", "203.0.113.7")
	extra.Name = "extra"
	f.apply("admin", DNSRecordAddAction, book.Docs["shop.example"].Revision, DNSRecordsChange{Domain: "shop.example", Record: extra}, state.Applied)
	recordsRefusal(t, f, recordsAdoption(t, "shop.example", hostRecords("203.0.113.1"), 6, second.Digest), "changed in this cluster")
	recordsRefusal(t, f, recordsRemoval("shop.example", 0, second.Digest), "changed in this cluster")
	// Records somebody set here are never taken over.
	f.apply("admin", DNSRecordAddAction, 0, DNSRecordsChange{Domain: "team.example", Record: dnsHost("mine", "203.0.113.8")}, state.Applied)
	recordsRefusal(t, f, recordsAdoption(t, "team.example", hostRecords("203.0.113.5"), 1, ""), "already has records set in this cluster")
}

// A takeback removes the document; the domain is free for a first adoption
// again; and the event of an adopt origin does not fail.
func TestDNSRecordsTakeback(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	item := recordsAdoption(t, "shop.example", hostRecords("203.0.113.1"), 3, "")
	f.apply("admin", AdoptDNSRecordsAction, 0, item, state.Applied)
	f.apply("admin", AdoptDNSRecordsAction, 0, recordsRemoval("shop.example", 0, item.Digest), state.Applied)
	book, err := f.p.DNSRecords(f.s)
	if err != nil || len(book.Docs) != 0 {
		t.Fatalf("after the takeback: %+v %v", book, err)
	}
	if items, _ := f.p.Adopted(f.s, "dns-records"); len(items) != 0 {
		t.Fatalf("a taken-back record is listed: %v", items)
	}
	f.apply("admin", AdoptDNSRecordsAction, 0, recordsAdoption(t, "shop.example", hostRecords("203.0.113.1"), 4, ""), state.Applied)
}

// The adopt origin is valid only beside its provenance.
func TestDNSRecordsAdoptOriginIsBound(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	item := recordsAdoption(t, "shop.example", hostRecords("203.0.113.1"), 3, "")
	f.apply("admin", AdoptDNSRecordsAction, 0, item, state.Applied)
	book, last, err := f.p.dnsRecords(f.s)
	if err != nil || last.Origin.Change.Action != AdoptDNSRecordsAction || !policyAdoptOrigin(last.Origin, last.Domain, book.Adopted) {
		t.Fatalf("last: %+v %v", last, err)
	}
	prov := book.Adopted["shop.example"]
	takeback, other := prov, prov
	takeback.TakenBack = true
	other.ExportDigest = strings.Repeat("0", 64)
	for name, adopted := range map[string]map[string]PolicyAdopted{
		"no provenance":      nil,
		"another domain":     {"team.example": prov},
		"takeback over data": {"shop.example": takeback},
		"another digest":     {"shop.example": other},
	} {
		if policyAdoptOrigin(last.Origin, last.Domain, adopted) {
			t.Fatalf("%s: the adopt origin was accepted", name)
		}
	}
}

type recordsTarget struct {
	t *testing.T
	f *nodeStorageFixture
}

func (r recordsTarget) Adopted(_ context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	items, err := r.f.p.Adopted(r.f.s, kind)
	if err != nil {
		return nil, err
	}
	out := map[string]exportbundle.Adopted{}
	for id, it := range items {
		out[id] = exportbundle.Adopted{Digest: it.Digest, NewID: it.NewID}
	}
	return out, nil
}

func (r recordsTarget) CanReplace(kind string) bool { return kind == "dns-records" }

func (r recordsTarget) Adopt(_ context.Context, a exportbundle.Adoption) (string, error) {
	_, res := r.f.try("admin", AdoptDNSRecordsAction, 0, a)
	switch {
	case res.Code == state.Applied, res.Code == state.NotMet && strings.Contains(res.Reason, "already adopted"):
	default:
		return "", fmt.Errorf("%v: %s", res.Code, res.Reason)
	}
	return a.OldID, nil
}

// The importer's plan: a record whose domain is not in the bundle is refused by
// name in the check, not skipped; with the domain in the bundle the sequence is
// adopt, skip, replace, remove, nothing, adopt.
func TestDNSRecordsThroughTheImporter(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	tg := recordsTarget{t, f}
	ctx := context.Background()
	bundle := func(id string, withDomain bool, recs ...dnsrecords.Records) exportbundle.Bundle {
		b := exportbundle.Bundle{ID: id}
		if withDomain {
			b.Items = append(b.Items, exportbundle.Item{Kind: "domains", OldID: "shop.example", OldRevision: 1, Data: json.RawMessage(`{"Op":"domain-add"}`)})
		}
		for i, r := range recs {
			data, _ := json.Marshal(DNSRecordsAdoption{Domain: "shop.example", Records: r})
			b.Items = append(b.Items, exportbundle.Item{Kind: "dns-records", OldID: "shop.example", OldRevision: uint64(i + 3), Data: data})
		}
		return b
	}
	if _, err := exportbundle.Plan(ctx, tg, bundle("b0", false, hostRecords("203.0.113.1"))); err == nil || !strings.Contains(err.Error(), "dns-records/shop.example") || !strings.Contains(err.Error(), "not in this bundle") {
		t.Fatalf("a record without its domain in the bundle: %v", err)
	}
	// The domain kind has no target here: plan only the records part.
	plan := func(b exportbundle.Bundle) string {
		t.Helper()
		steps, err := exportbundle.Plan(ctx, tg, b)
		if err != nil {
			t.Fatalf("plan %s: %v", b.ID, err)
		}
		var out []string
		for _, s := range steps {
			if s.Kind == "dns-records" {
				out = append(out, s.Action+" "+s.OldID)
			}
		}
		return strings.Join(out, ", ")
	}
	one, two := hostRecords("203.0.113.1"), hostRecords("203.0.113.1", "203.0.113.2")
	run := func(b exportbundle.Bundle, item dnsrecords.Records, rev uint64, replaces string) {
		t.Helper()
		a := recordsAdoption(t, "shop.example", item, rev, replaces)
		if item == nil {
			a = recordsRemoval("shop.example", rev, replaces)
		}
		f.apply("admin", AdoptDNSRecordsAction, 0, a, state.Applied)
	}
	if got := plan(bundle("b1", true, one)); got != "adopt shop.example" {
		t.Fatalf("first plan: %q", got)
	}
	run(bundle("b1", true, one), one, 3, "")
	if got := plan(bundle("b1", true, one)); got != "skip shop.example" {
		t.Fatalf("second plan: %q", got)
	}
	if got := plan(bundle("b2", true, two)); got != "replace shop.example" {
		t.Fatalf("changed plan: %q", got)
	}
	if got := plan(bundle("b3", true)); got != "remove shop.example" {
		t.Fatalf("left plan: %q", got)
	}
}
