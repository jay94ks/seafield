// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/permit"
)

type allEntrances struct{}

func (allEntrances) Entrance(string, string, string) tree.VPNEntrance { return tree.VPNEntranceOK }

// switchEntrances answers every entrance question with one settable answer.
type switchEntrances struct{ answer tree.VPNEntrance }

func (s *switchEntrances) Entrance(string, string, string) tree.VPNEntrance { return s.answer }

func (f *l4Fixture) installVPN(app string) {
	f.t.Helper()
	addr := "udp://node-a:" + "51820"
	cfg := `{"App":"` + app + `","Sources":["10.0.0.0/8"]}`
	seat := tree.Op{Op: tree.OpRoutableSet, Address: addr, Value: mustMarshal(f.t, tree.RoutableValue{Kind: tree.PointUDP, Routable: &tree.RoutableRef{Kind: "ingress/vpn:v1", Resolved: "ingress/vpn:v1", Config: []byte(cfg)}})}
	actor := tree.Actor{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "team"}, Ports: f.book, VPN: allEntrances{}}
	r, err := tree.Apply(tree.Tree{}, actor, []tree.Op{seat}, 1)
	if err != nil {
		f.t.Fatal(err)
	}
	f.tree = r.Tree
	f.m.SetTree(2, r.Tree, treeTestResolver)
	f.m.OpenTree()
}

// The node answers the VPN daemon's seat query from the installed tree: a
// seat needs no slot, the gateway binds nothing for it, and the version moves
// only when the list really changes (a repeated sync wakes nobody).
func TestVPNSeatsAreServedToTheDaemonByQuery(t *testing.T) {
	f := newL4Fixture(t)
	if l, v := f.m.VPNSeats(); len(l) != 0 || v != 0 {
		t.Fatal(l, v)
	}
	f.installVPN("vpn")
	// No virtual apps book yet: a seat is never served on a guess.
	f.sync()
	if l, _ := f.m.VPNSeats(); len(l) != 0 {
		t.Fatal("a seat was served before the virtual apps book was read", l)
	}
	ent := &switchEntrances{answer: tree.VPNEntranceOK}
	f.m.SetVPNEntrances(ent)
	f.sync()
	l, v1 := f.m.VPNSeats()
	if len(l) != 1 || l[0].App != "vpn" || l[0].Tenant != "team" || l[0].Port != 51820 || len(l[0].Sources) != 1 || l[0].Node() != "node-a" {
		t.Fatal(l)
	}
	f.sync()
	if _, v := f.m.VPNSeats(); v != v1 {
		t.Fatal("an unchanged list moved the version", v, v1)
	}
	// A waiting query returns at once for an older version, and blocks on the
	// current one until the list changes.
	if _, v, err := f.m.WaitVPNSeats(context.Background(), 0); err != nil || v != v1 {
		t.Fatal(v, err)
	}
	done := make(chan []VPNSeat, 1)
	go func() {
		l, _, _ := f.m.WaitVPNSeats(context.Background(), v1)
		done <- l
	}()
	select {
	case <-done:
		t.Fatal("the query returned with nothing changed")
	case <-time.After(100 * time.Millisecond):
	}
	// The permit is revoked: the seat is not served, the tree keeps it.
	good := f.book
	f.book = permit.NewPortBook([32]byte{1})
	f.sync()
	select {
	case l := <-done:
		if len(l) != 0 {
			t.Fatal(l)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the waiting query was not woken")
	}
	// The permit returns and the seat is back.
	f.book = good
	f.sync()
	if l, _ := f.m.VPNSeats(); len(l) != 1 {
		t.Fatal(l)
	}
	// The app drops this node from its entrances, or the app goes: the seat
	// comes down (the tree keeps it), and comes back with the entrance.
	for _, gone := range []tree.VPNEntrance{tree.VPNNotEntrance, tree.VPNNoApp} {
		ent.answer = gone
		f.sync()
		if l, _ := f.m.VPNSeats(); len(l) != 0 {
			t.Fatal("a seat was served though the node is no longer an entrance", gone, l)
		}
		ent.answer = tree.VPNEntranceOK
		f.sync()
		if l, _ := f.m.VPNSeats(); len(l) != 1 {
			t.Fatal("the seat did not come back with its entrance", gone, l)
		}
	}
	// A closed gate serves none.
	f.m.CloseTree()
	f.sync()
	if l, _ := f.m.VPNSeats(); len(l) != 0 {
		t.Fatal("a seat served behind a closed tree gate", l)
	}
	// A cancelled wait ends with its context's error and the current list.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, v := f.m.VPNSeats()
	if _, _, err := f.m.WaitVPNSeats(ctx, v); err == nil {
		t.Fatal("a cancelled wait returned no error")
	}
	// Another node serves none of it.
	f.m.OpenTree()
	if err := f.m.SyncL4("node-z", f.book); err != nil {
		t.Fatal(err)
	}
	if l, _ := f.m.VPNSeats(); len(l) != 0 {
		t.Fatal(l)
	}
}

// The anchor asks the same question the entrance's own daemon is served its
// seats by: placement, port grant and entrance entry must all hold.
func TestEntranceServesNeedsPlacementGrantAndEntrance(t *testing.T) {
	f := newL4Fixture(t)
	f.installVPN("vpn")
	tr := f.tree
	ent := &switchEntrances{answer: tree.VPNEntranceOK}
	if !EntranceServes(tr, "node-a", f.book, ent, "team", "vpn") {
		t.Fatal("a placed, granted entrance does not serve")
	}
	if EntranceServes(tr, "node-b", f.book, ent, "team", "vpn") {
		t.Fatal("a node the seat is not placed on serves")
	}
	if EntranceServes(tr, "node-a", f.book, ent, "team", "other") || EntranceServes(tr, "node-a", f.book, ent, "other", "vpn") {
		t.Fatal("another app or tenant is served")
	}
	ent.answer = tree.VPNNotEntrance
	if EntranceServes(tr, "node-a", f.book, ent, "team", "vpn") {
		t.Fatal("a node that left the entrance list serves")
	}
	ent.answer = tree.VPNNoApp
	if EntranceServes(tr, "node-a", f.book, ent, "team", "vpn") {
		t.Fatal("a deleted virtual app is served")
	}
	ent.answer = tree.VPNEntranceOK
	if EntranceServes(tr, "node-a", permit.NewPortBook([32]byte{}), ent, "team", "vpn") {
		t.Fatal("a seat without a port grant is served")
	}
	if EntranceServes(tr, "node-a", f.book, nil, "team", "vpn") {
		t.Fatal("a seat is served before the virtual apps book is read")
	}
}
