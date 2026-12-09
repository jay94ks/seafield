// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"encoding/json"
	"testing"
)

var (
	admin  = Actor{Owner: Owner{Kind: OwnerCluster}, Admin: true}
	team   = Actor{Owner: Owner{Kind: OwnerTenant, Tenant: "team"}}
	shop   = Actor{Owner: Owner{Kind: OwnerApp, Tenant: "team", App: "shop"}, Auto: &Auto{By: "app/shop"}}
	other  = Actor{Owner: Owner{Kind: OwnerApp, Tenant: "team", App: "other"}, Auto: &Auto{By: "app/other"}}
	system = Actor{Owner: Owner{Kind: OwnerCluster}, System: true}
)

func val(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func must(t *testing.T, tr Tree, actor Actor, ops ...Op) Tree {
	t.Helper()
	r, err := Apply(tr, actor, ops, 1)
	if err != nil {
		t.Fatal(err)
	}
	return r.Tree
}

func refused(t *testing.T, tr Tree, actor Actor, code Code, ops ...Op) {
	t.Helper()
	_, err := Apply(tr, actor, ops, 1)
	if CodeOf(err) != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}

func lb(name string) SlotValue {
	return SlotValue{Kind: SlotBalance, Entries: []Entry{{Target: Target{Kind: TargetApp, Tenant: "team", Name: name, Service: "web", Port: 80}}}}
}

func base(t *testing.T) Tree {
	tr := must(t, Tree{}, admin, Op{Op: OpDomainAdd, Address: "example.com", Value: val(t, DomainValue{Owner: Owner{Kind: OwnerTenant, Tenant: "team"}})})
	return tr
}

func TestDeployOwnsItsSlots(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, shop, Op{Op: OpSlotAdd, Address: "shop.example.com/api", Value: val(t, lb("shop"))})
	// the same definition writes again: kept, still Auto
	tr = must(t, tr, shop, Op{Op: OpSlotAdd, Address: "shop.example.com/api", Value: val(t, lb("shop"))})
	// another app may not take it
	refused(t, tr, other, CodeSlotTaken, Op{Op: OpSlotAdd, Address: "shop.example.com/api", Value: val(t, lb("other"))})
	// a person may not edit it, but may switch it off
	refused(t, tr, team, CodeAutoOwned, Op{Op: OpSlotUpdate, Address: "shop.example.com/api", Value: val(t, lb("shop"))})
	tr = must(t, tr, team, Op{Op: OpEnable, Address: "shop.example.com/api", Value: val(t, EnableValue{On: false})})
	if s := tr.Slots[SlotID(addr(t, "shop.example.com/api"), false, "")]; !s.Off || s.Auto == nil {
		t.Fatalf("off auto slot: %+v", s)
	}
	// a deploy that writes it again keeps it off
	tr = must(t, tr, shop, Op{Op: OpSlotAdd, Address: "shop.example.com/api", Value: val(t, lb("shop"))})
	if !tr.Slots[SlotID(addr(t, "shop.example.com/api"), false, "")].Off {
		t.Fatal("redeploy turned it on")
	}
}

func TestManualConflictAndRemoval(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, team, Op{Op: OpSlotAdd, Address: "shop.example.com/", Value: val(t, lb("hand"))})
	refused(t, tr, shop, CodeManualConflict, Op{Op: OpSlotAdd, Address: "shop.example.com/", Value: val(t, lb("shop"))})
	// a definition removing what is not its own never fails
	r, err := Apply(tr, shop, []Op{{Op: OpSlotRemove, Address: "shop.example.com/"}}, 2)
	if err != nil || len(r.Tree.Slots) != 1 || len(r.Warnings) != 1 {
		t.Fatalf("%v %v", err, r.Warnings)
	}
}

func TestDomainRequest(t *testing.T) {
	tr := must(t, Tree{}, admin, Op{Op: OpDomainAdd, Address: "corp.com"})
	refused(t, tr, team, CodeNotOwner, Op{Op: OpSlotAdd, Address: "shop.corp.com/", Value: val(t, lb("x"))})
	asker := team
	asker.User, asker.At = "kim", 1700000000
	tr = must(t, tr, asker, Op{Op: OpDomainRequest, Address: "shop.corp.com"})
	host := tr.Points[PointID(PointHost, addr(t, "shop.corp.com"))]
	if host.Request == nil || host.Request.By != "kim" || host.Request.At != 1700000000 {
		t.Fatalf("request not recorded: %+v", host.Request)
	}
	refused(t, tr, team, CodeNotOwner, Op{Op: OpSlotAdd, Address: "shop.corp.com/", Value: val(t, lb("x"))})
	if m := Build(tr).Match("shop.corp.com", 443, "/"); m.Slot != "" {
		t.Fatal("pending host served")
	}
	tr = must(t, tr, admin, Op{Op: OpDomainApprove, Address: "shop.corp.com"})
	if tr.Points[PointID(PointHost, addr(t, "shop.corp.com"))].Request != nil {
		t.Fatal("request kept after approval")
	}
	tr = must(t, tr, team, Op{Op: OpSlotAdd, Address: "shop.corp.com/", Value: val(t, lb("x"))})
	if m := Build(tr).Match("shop.corp.com", 443, "/a"); m.Slot == "" {
		t.Fatal("approved host not served")
	}
	refused(t, tr, team, CodeDomainUnknown, Op{Op: OpSlotAdd, Address: "elsewhere.org/", Value: val(t, lb("x"))})
}

func TestPortsAndPatterns(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, team, Op{Op: OpSlotAdd, Address: "a.example.com/", Value: val(t, lb("x"))})
	refused(t, tr, team, CodePortOverlap, Op{Op: OpSlotAdd, Address: "a.example.com:443/x", Value: val(t, lb("y"))})
	tr = must(t, tr, team, Op{Op: OpSlotAdd, Address: "a.example.com:8443/", Value: val(t, lb("y"))})
	refused(t, tr, team, CodePortSecurity, Op{Op: OpPortAdd, Address: "a.example.com:8443", Value: val(t, PortValue{Ports: []Port{{Number: 8443, Protocols: []string{ProtoHTTP3}}}})})
	refused(t, tr, team, CodePatternChild, Op{Op: OpSlotAdd, Address: "a.example.com/v?/x", Value: val(t, lb("z"))})
	tr = must(t, tr, team,
		Op{Op: OpSlotAdd, Address: "a.example.com/api/v?", Value: val(t, lb("p1"))},
		Op{Op: OpSlotAdd, Address: "a.example.com/api/v[12]", Value: val(t, lb("p2"))})
	p2 := SlotID(addr(t, "a.example.com/api/v[12]"), false, "")
	p1 := SlotID(addr(t, "a.example.com/api/v?"), false, "")
	tr = must(t, tr, team, Op{Op: OpPatternReorder, Slot: p2, Value: val(t, ReorderValue{Before: p1})})
	if m := Build(tr).Match("a.example.com", 443, "/api/v1"); m.Slot != p2 {
		t.Fatalf("pattern order: %q", m.Slot)
	}
	refused(t, tr, team, CodeSlotTaken, Op{Op: OpSlotAdd, Address: "a.example.com/*", Value: val(t, lb("w"))})
}

func TestErrorRulesAndACME(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, team,
		Op{Op: OpSlotAdd, Address: "a.example.com/", Value: val(t, lb("x"))},
		Op{Op: OpSlotAdd, Address: "a.example.com", Value: val(t, SlotValue{Kind: SlotStatic, Internal: true, Name: "maint", Static: &Static{Status: 503, Body: []byte("down")}})})
	maint := SlotID(Address{Host: "a.example.com", Path: "/"}, true, "maint")
	tr = must(t, tr, team, Op{Op: OpErrorAdd, Address: "a.example.com/", Value: val(t, ErrorValue{Rule: ErrorRule{Match: []string{"5xx"}, To: maint}})})
	refused(t, tr, team, CodeSlotInUse, Op{Op: OpSlotRemove, Slot: maint})
	refused(t, tr, team, CodeMappableReserved, Op{Op: OpACMEReserve, Address: "a.example.com"})
	tr = must(t, tr, system, Op{Op: OpACMEReserve, Address: "a.example.com"})
	refused(t, tr, team, CodeMappableReserved, Op{Op: OpSlotAdd, Address: "a.example.com/.well-known/acme-challenge/x", Value: val(t, lb("y"))})
	m := Build(tr).Match("a.example.com", 80, "/.well-known/acme-challenge/tok")
	if m.Routable == "" || m.Rest != "/tok" {
		t.Fatalf("acme: %+v", m)
	}
}
