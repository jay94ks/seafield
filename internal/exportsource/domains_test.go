// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestDomainsAreTheDomainAddOpsOfTheRegisteredDomainPoints(t *testing.T) {
	host := func(h string) tree.Address { return tree.Address{Host: h} }
	tr := tree.Tree{Points: map[string]tree.Point{
		"h1": {ID: "h1", Kind: tree.PointHost, Address: host("shop.example.com"), Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}, Domain: true, Since: 12},
		"h2": {ID: "h2", Kind: tree.PointHost, Address: host("cmdlet.run"), Owner: tree.Owner{Kind: tree.OwnerCluster}, Domain: true},
		"h3": {ID: "h3", Kind: tree.PointHost, Address: host("www.shop.example.com"), Owner: tree.Owner{Kind: tree.OwnerApp, Tenant: "shop", App: "web"}}, // not a domain
		"p1": {ID: "p1", Kind: tree.PointPath, Address: tree.Address{Host: "shop.example.com", Path: "/api"}},
	}}
	recs, err := Domains(tr)
	if err != nil || len(recs) != 2 || recs[0].OldID != "cmdlet.run" || recs[1].OldID != "shop.example.com" {
		t.Fatal(err, recs)
	}
	var op tree.Op
	if err := json.Unmarshal(recs[1].Data, &op); err != nil || op.Op != tree.OpDomainAdd || op.Address != "shop.example.com" {
		t.Fatal("not a domain-add op", err, string(recs[1].Data))
	}
	var v tree.DomainValue
	if err := json.Unmarshal(op.Value, &v); err != nil || v.Owner != (tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}) {
		t.Fatal("owner lost", err, v)
	}
	if recs[1].OldRevision != 12 || recs[0].OldRevision != 1 {
		t.Fatal("revision", recs[0].OldRevision, recs[1].OldRevision)
	}
}

func TestDomainsRefuseAPointWithoutAHost(t *testing.T) {
	if _, err := Domains(tree.Tree{Points: map[string]tree.Point{"x": {ID: "x", Domain: true}}}); err == nil {
		t.Fatal("a hostless domain point was exported")
	}
}
