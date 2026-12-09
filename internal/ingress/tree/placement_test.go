// SPDX-License-Identifier: Apache-2.0

package tree

import "testing"

func placementOp(t *testing.T, address string, places ...Place) Op {
	return Op{Op: OpPlacementSet, Address: address, Value: val(t, PlacementValue{Kind: PointHost, Placement: places})}
}

// placement-set names where a mappable runs; only a cluster manager sets
// it, and clearing it drops a point that holds nothing else.
func TestPlacementSet(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, shop, Op{Op: OpSlotAdd, Address: "shop.example.com/", Value: val(t, lb("shop"))})
	at := "shop.example.com"
	id := PointID(PointHost, Address{Host: at})
	refused(t, tr, team, CodeNotOwner, placementOp(t, at, Place{Node: "jay2"}))
	refused(t, tr, shop, CodeNotOwner, placementOp(t, at, Place{Node: "jay2"}))
	for _, bad := range [][]Place{
		{{}},
		{{Node: "Jay2"}},
		{{Gateway: "public"}},
		{{Node: "jay2"}, {Node: "jay2"}},
	} {
		refused(t, tr, admin, CodePlacementInvalid, placementOp(t, at, bad...))
	}
	tr = must(t, tr, admin, placementOp(t, at, Place{Node: "jay2", Gateway: "external"}))
	p, ok := tr.Points[id]
	if !ok || p.Pinned || len(p.Placement) != 1 || p.Owner != (Owner{Kind: OwnerTenant, Tenant: "team"}) {
		t.Fatalf("placed point %+v", p)
	}
	v := Build(tr)
	m := v.Match(at, 443, "/")
	if !v.Placed(m, "jay2", "external") || v.Placed(m, "vps1", "external") {
		t.Fatal("placement not honored")
	}
	if v.CertificateHolder(at, "vps1", map[string][]uint16{"external": {80, 443}}) || !v.CertificateHolder(at, "jay2", nil) {
		t.Fatal("key holder ignores the placement")
	}
	tr = must(t, tr, system, placementOp(t, at))
	if _, ok := tr.Points[id]; ok {
		t.Fatal("cleared placement left a bare point")
	}
	if !Build(tr).Placed(Build(tr).Match(at, 443, "/"), "vps1", "external") {
		t.Fatal("cleared placement still limits")
	}
	// clearing where nothing is placed names no mappable
	refused(t, tr, admin, CodeSlotUnknown, placementOp(t, at))
	// a host no domain covers cannot be placed
	refused(t, tr, admin, CodeDomainUnknown, placementOp(t, "other.test", Place{Node: "jay2"}))
}

// minimal-errors-set is the host:port owner's toggle; clearing it drops a
// port point that holds nothing else.
func TestMinimalErrorsSet(t *testing.T) {
	tr := base(t)
	at := "shop.example.com:443"
	set := func(on bool) Op {
		return Op{Op: OpMinimalErrors, Address: at, Value: val(t, MinimalErrorsValue{On: on})}
	}
	refused(t, tr, Actor{Owner: Owner{Kind: OwnerTenant, Tenant: "other"}}, CodeNotOwner, set(true))
	refused(t, tr, shop, CodeOpNotAllowed, set(true))
	tr = must(t, tr, team, set(true))
	var port *Point
	for _, p := range tr.Points {
		if p.Kind == PointPort {
			port = &p
		}
	}
	if port == nil || !port.MinimalErrors || port.Pinned || port.Address.Host != "shop.example.com" {
		t.Fatalf("toggle point %+v", port)
	}
	tr = must(t, tr, admin, set(false))
	for _, p := range tr.Points {
		if p.Kind == PointPort {
			t.Fatal("cleared toggle left a bare point", p)
		}
	}
	refused(t, tr, team, CodeSlotUnknown, set(false))
}
