// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// The domain permit of an app slot ends when the host is delegated away:
// the gateway stops serving the slot and the backend grant table closes for
// it, at the next tree revision (the app keeps running).
func TestARevokedDomainPermitStopsServingAndGranting(t *testing.T) {
	tr := grantTree(t, []tree.Place{{Node: "vps-1"}})
	hostID := tree.PointID(tree.PointHost, tree.Address{Host: "shop.example.com"})
	p := tr.Points[hostID]
	granted := func(tr tree.Tree) bool {
		self, other := [32]byte{1}, [32]byte{2}
		q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
		_, ok := buildGrantTable(grantPlacement(tr), keys, grantProjection(self, other, false), self, grantNow).allows("vps-1", vpsKey, q, grantNow)
		return ok
	}
	served := func(tr tree.Tree) bool {
		m := tree.Build(tr).Match("shop.example.com", 443, "/")
		return m.Slot != "" && tree.Build(tr).Placed(m, "vps-1", "")
	}
	if !served(tr) || !granted(tr) {
		t.Fatal("not served or not granted while the tenant holds the host")
	}
	p.Owner = tree.Owner{Kind: tree.OwnerTenant, Tenant: "other"}
	tr.Points[hostID] = p
	if served(tr) {
		t.Error("the gateway still serves the slot of a tenant that lost the host")
	}
	if granted(tr) {
		t.Error("the grant table still grants the backend of a slot without permit")
	}
}
