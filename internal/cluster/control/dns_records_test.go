// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/dnsrecords"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func dnsText(v string) *string { return &v }

func dnsHost(id, addr string) *dnsrecords.Record {
	return &dnsrecords.Record{ID: id, Name: "@", Kind: dnsrecords.KindHostV4, Slots: []dnsrecords.Slot{{ID: "a", Manual: true, SourceText: dnsText(addr)}}}
}

// A record is added and read back (a 0.1.0 baseline action: the entry
// names no feature), and the refusals are typed in the plan.
func TestDNSRecordsBook(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "shop.example", "")
	add := DNSRecordsChange{Domain: "shop.example", Record: dnsHost("web", "203.0.113.1")}
	f.apply("admin", DNSRecordAddAction, 0, add, state.Applied)
	book, err := f.p.DNSRecords(f.s)
	doc := book.Docs["shop.example"]
	if err != nil || doc.Revision != 1 || len(doc.Records) != 1 || doc.Records[0].TTL != dnsrecords.DefaultTTL || doc.Owner.Kind != tree.OwnerCluster {
		t.Fatal(doc, err)
	}
	v, err := f.p.ReadDNSRecords(f.s, f.sessions["admin"], 2, DNSRecordsQuery{Domain: "shop.example"})
	if err != nil || v.Doc == nil || v.Left || len(v.Slots["web/a"].Resolved) != 1 || v.Slots["web/a"].Resolved[0] != "203.0.113.1" {
		t.Fatal("read", v, err)
	}
	if v, err = f.p.ReadDNSRecords(f.s, f.sessions["admin"], 2, DNSRecordsQuery{}); err != nil || len(v.Summary) != 1 || v.Summary[0].Records != 1 {
		t.Fatal("summary", v, err)
	}
	// Expected is the document's revision.
	f.apply("admin", DNSRecordAddAction, 0, DNSRecordsChange{Domain: "shop.example", Record: dnsHost("web6", "203.0.113.2")}, state.ConditionFailed)
	plan := func(action string, q DNSRecordsChange, expected uint64) string {
		t.Helper()
		book, _ := f.p.DNSRecords(f.s)
		_, err := f.p.planDNSRecords(f.s, book, action, q, expected, true)
		return dnsrecords.CodeOf(err)
	}
	if got := plan(DNSRecordAddAction, DNSRecordsChange{Domain: "shop.example", Record: dnsHost("web6", "203.0.113.2")}, 0); got != dnsrecords.CodeStale {
		t.Fatal("stale", got)
	}
	if got := plan(DNSRecordAddAction, DNSRecordsChange{Domain: "none.example", Record: dnsHost("web", "203.0.113.2")}, 0); got != dnsrecords.CodeDomainUnknown {
		t.Fatal("unknown domain", got)
	}
	bad := dnsHost("web", "203.0.113.2")
	bad.ID, bad.TTL = "ttl", 4
	if got := plan(DNSRecordAddAction, DNSRecordsChange{Domain: "shop.example", Record: bad}, 1); got != dnsrecords.CodeTTLRange {
		t.Fatal("ttl", got)
	}
	slot := dnsrecords.Slot{ID: "n", SourceNode: dnsText("no-such-node")}
	if got := plan(DNSSlotAddAction, DNSRecordsChange{Domain: "shop.example", RecordID: "web", Slot: &slot}, 1); got != dnsrecords.CodeSourceNoAddress {
		t.Fatal("node without address", got)
	}
	book, _ = f.p.DNSRecords(f.s)
	if _, err := f.p.planDNSRecords(f.s, book, DNSSlotAddAction, DNSRecordsChange{Domain: "shop.example", RecordID: "web", Slot: &slot}, 1, false); dnsrecords.CodeOf(err) != dnsrecords.CodeSourceNodeAdmin {
		t.Fatal("tenant picks a node", err)
	}
	// A stored node slot whose node has no address (any more) does not
	// stop a TTL change, not even a tenant's; picking another node does.
	book, _ = f.p.DNSRecords(f.s)
	held := book.Docs["shop.example"]
	held.Records = []dnsrecords.Record{*dnsHost("web", "203.0.113.1")}
	held.Records[0].Slots = append(held.Records[0].Slots, slot)
	book.Docs["shop.example"] = held
	set := held.Records[0]
	set.TTL = 60
	set.Slots = append([]dnsrecords.Slot(nil), set.Slots...)
	for _, admin := range []bool{true, false} {
		if _, err := f.p.planDNSRecords(f.s, book, DNSRecordSetAction, DNSRecordsChange{Domain: "shop.example", Record: &set}, 1, admin); err != nil {
			t.Fatal("ttl change keeping a node slot", admin, err)
		}
	}
	set.Slots[1] = dnsrecords.Slot{ID: "n", SourceNode: dnsText("other-node")}
	if _, err := f.p.planDNSRecords(f.s, book, DNSRecordSetAction, DNSRecordsChange{Domain: "shop.example", Record: &set}, 1, false); dnsrecords.CodeOf(err) != dnsrecords.CodeSourceNodeAdmin {
		t.Fatal("tenant moves a node slot", err)
	}
	f.apply("admin", DNSRecordRemoveAction, 1, DNSRecordsChange{Domain: "shop.example", RecordID: "web"}, state.Applied)
	if book, _ = f.p.DNSRecords(f.s); len(book.Docs) != 0 {
		t.Fatal("empty document kept", book.Docs)
	}
	if used, err := commandFeatures(UserOperation{Change: Change{Action: DNSSlotSetAction, Payload: mustJSON(t, add)}}); err != nil || !used.Empty() {
		t.Fatal("features", used, err)
	}
}

// A document is bound to its domain's owner and generation: when the
// domain is removed and added again for another tenant, the old records
// left it (shown as Left, not edited) and a write needs dns-records-clear
// first (tech lead 2026-12-01: no taking over another's records).
func TestDNSRecordsLeaveTheirDomain(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "team.example", "tenant")
	trees, _ := f.p.IngressTree(f.s)
	first, _ := domainPoint(trees.Tree, "team.example")
	if first.Since == 0 {
		t.Fatal("domain-add stamps no generation")
	}
	f.apply("admin", DNSRecordAddAction, 0, DNSRecordsChange{Domain: "team.example", Record: dnsHost("web", "203.0.113.1")}, state.Applied)
	f.apply("admin", IngressTreeChangeAction, trees.Roots[IngressClusterScope], IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainRemove, "team.example", nil)}}, state.Applied)
	treeDomain(t, f, "team.example", "other")
	book, _ := f.p.DNSRecords(f.s)
	trees, _ = f.p.IngressTree(f.s)
	doc := book.Docs["team.example"]
	if !doc.Left(trees.Tree) || doc.Owner.Tenant != "tenant" {
		t.Fatal("old document still bound", doc)
	}
	if v, err := f.p.ReadDNSRecords(f.s, f.sessions["admin"], 2, DNSRecordsQuery{Domain: "team.example"}); err != nil || !v.Left || v.Slots != nil {
		t.Fatal("left document read", v, err)
	}
	// The new owner's first write does not take the old document over.
	f.apply("admin", DNSRecordAddAction, 0, DNSRecordsChange{Domain: "team.example", Record: dnsHost("web", "203.0.113.9")}, state.ConditionFailed)
	f.apply("admin", DNSRecordAddAction, doc.Revision, DNSRecordsChange{Domain: "team.example", Record: dnsHost("mail", "203.0.113.9")}, state.ConditionFailed)
	if _, err := f.p.planDNSRecords(f.s, book, DNSRecordAddAction, DNSRecordsChange{Domain: "team.example", Record: dnsHost("mail", "203.0.113.9")}, doc.Revision, true); dnsrecords.CodeOf(err) != dnsrecords.CodeStale {
		t.Fatal("plan", err)
	}
	f.apply("admin", DNSRecordsClearAction, doc.Revision, DNSRecordsChange{Domain: "team.example"}, state.Applied)
	f.apply("admin", DNSRecordAddAction, 0, DNSRecordsChange{Domain: "team.example", Record: dnsHost("web", "203.0.113.9")}, state.Applied)
	book, _ = f.p.DNSRecords(f.s)
	if d := book.Docs["team.example"]; d.Owner.Tenant != "other" || d.Left(trees.Tree) || d.Records[0].Slots[0].SourceText == nil || *d.Records[0].Slots[0].SourceText != "203.0.113.9" {
		t.Fatal("new document", d)
	}
	// clear refuses a document still bound to its domain.
	f.apply("admin", DNSRecordsClearAction, book.Docs["team.example"].Revision, DNSRecordsChange{Domain: "team.example"}, state.ConditionFailed)
}

// A domain-add stamps a generation with no feature named: dns-records is
// the 0.1.0 baseline.
func TestDomainAddStampsGenerationWithoutFeature(t *testing.T) {
	f := newNodeStorageFixture(t)
	treeDomain(t, f, "old.example", "")
	trees, _ := f.p.IngressTree(f.s)
	if p, _ := domainPoint(trees.Tree, "old.example"); p.Since == 0 {
		t.Fatal("no generation stamped")
	}
	op := UserOperation{Change: Change{Action: IngressTreeChangeAction, Payload: mustJSON(t, IngressTreeChange{Scope: IngressClusterScope})}}
	if used, err := f.p.CommandFeatures(op, f.s, buildinfo.Own); err != nil || !used.Empty() {
		t.Fatal("tree change named a feature", used, err)
	}
}
