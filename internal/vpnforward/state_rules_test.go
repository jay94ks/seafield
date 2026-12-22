// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/permit"
	"github.com/jay94ks/seafield/internal/sfcp"
)

type allOK struct{}

func (allOK) Entrance(string, string, string) tree.VPNEntrance { return tree.VPNEntranceOK }

// committed builds the state of a cluster with one virtual app team/vpn whose
// entrance seat is placed on node-a with a port grant.
func committed(t *testing.T, grant bool, gateways ...string) Committed {
	t.Helper()
	book := permit.NewPortBook([32]byte{1})
	if grant {
		var err error
		if book, err = book.Grant(permit.PortPermit{Tenant: "team", Node: "node-a", Lo: 51820, Hi: 51820}, 0); err != nil {
			t.Fatal(err)
		}
	}
	v, err := json.Marshal(tree.RoutableValue{Kind: tree.PointUDP, Routable: &tree.RoutableRef{Kind: "ingress/vpn:v1", Resolved: "ingress/vpn:v1", Config: []byte(`{"App":"vpn","Sources":["10.0.0.0/8"]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	seat := tree.Op{Op: tree.OpRoutableSet, Address: "udp://node-a:51820", Value: v}
	// The seat is admitted with the grant it needs; a later revoke is a book
	// change, which the rules see in Ports.
	admit, err := permit.NewPortBook([32]byte{1}).Grant(permit.PortPermit{Tenant: "team", Node: "node-a", Lo: 51820, Hi: 51820}, 0)
	if err != nil {
		t.Fatal(err)
	}
	r, err := tree.Apply(tree.Tree{}, tree.Actor{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "team"}, Ports: admit, VPN: allOK{}}, []tree.Op{seat}, 1)
	if err != nil {
		t.Fatal(err)
	}
	return Committed{
		Tree:  r.Tree,
		Ports: book,
		Apps:  control.VirtualApps{Apps: []control.VirtualApp{{Tenant: "team", App: "vpn", Gateways: gateways, Anchors: []string{"node-m"}}}},
		Addresses: control.VPNAddresses{Addresses: []control.VPNAddress{
			{Tenant: "team", App: "vpn", User: "u", Credential: "k1", Address: "10.9.0.5"},
			{Tenant: "other", App: "vpn", User: "u", Credential: "k2", Address: "10.9.0.6"},
		}},
		NodeOf: func(k sfcp.Identity) (string, bool) {
			switch k {
			case gA:
				return "node-a", true
			case gB:
				return "node-b", true
			}
			return "", false
		},
	}
}

// The anchor admits an entrance only while placement, port grant and the
// app's entrance entry all hold; any one lost refuses the next packet.
func TestStateRulesNeedPlacementGrantAndEntranceEntry(t *testing.T) {
	id := AppID("team", "vpn")
	if why := NewStateRules(committed(t, true, "node-a")).Entrance(id, gA); why != "" {
		t.Fatalf("a placed, granted, listed entrance: %q", why)
	}
	cases := map[string]struct {
		c   Committed
		key sfcp.Identity
	}{
		"no port grant":      {committed(t, false, "node-a"), gA},
		"left the entrances": {committed(t, true, "node-z"), gA},
		"seat is elsewhere":  {committed(t, true, "node-b"), gB},
		"not a member":       {committed(t, true, "node-a"), sfcp.Identity{99}},
	}
	for name, tc := range cases {
		if why := NewStateRules(tc.c).Entrance(id, tc.key); why == "" {
			t.Fatalf("%s: admitted", name)
		}
	}
	if why := NewStateRules(committed(t, true, "node-a")).Entrance(AppID("team", "nope"), gA); why == "" {
		t.Fatal("an unknown app admitted")
	}
	// the app id is domain separated and depends on both names
	if AppID("team", "vpn") == AppID("team", "vpn2") || AppID("a", "bc") == AppID("ab", "c") {
		t.Fatal("app ids collide")
	}
}

// Only the addresses reserved for keys of this app belong to it.
func TestStateRulesOwnOnlyTheAppsReservedAddresses(t *testing.T) {
	r := NewStateRules(committed(t, true, "node-a"))
	id := AppID("team", "vpn")
	if !r.Owns(id, netip.MustParseAddr("10.9.0.5")) {
		t.Fatal("a reserved address is not owned")
	}
	if r.Owns(id, netip.MustParseAddr("10.9.0.6")) {
		t.Fatal("another tenant's address is owned")
	}
	if r.Owns(id, netip.MustParseAddr("10.9.0.1")) {
		t.Fatal("an unreserved address is owned")
	}
	if r.Owns(AppID("other", "vpn"), netip.MustParseAddr("10.9.0.6")) {
		t.Fatal("an app that is not in the book owns addresses")
	}
}

// Wired together: the anchor built over StateRules stops a revoked entrance on
// the very next packet.
func TestAnchorOverStateRulesStopsOnRevoke(t *testing.T) {
	id := AppID("team", "vpn")
	i, l := &inj{}, &link{}
	rules := NewStateRules(committed(t, true, "node-a"))
	swap := newSwap(rules)
	a := NewAnchor(sfcp.Identity{7}, swap, i, l)
	pk := v4(netip.MustParseAddr("10.9.0.5"), cont, 8, 17)
	a.Handle(gA, sfcp.IngressVPNUp, id, pk)
	swap.set(NewStateRules(committed(t, false, "node-a"))) // the port grant is revoked
	a.Handle(gA, sfcp.IngressVPNUp, id, pk)
	if len(i.got) != 1 {
		t.Fatalf("%d packets injected after the revoke, want 1 in all", len(i.got))
	}
}

// swapRules is a Rules whose snapshot is replaced as the books change.
type swapRules struct{ p atomic.Pointer[StateRules] }

func newSwap(r *StateRules) *swapRules { s := &swapRules{}; s.p.Store(r); return s }
func (s *swapRules) set(r *StateRules) { s.p.Store(r) }
func (s *swapRules) Entrance(a [32]byte, n sfcp.Identity) string {
	return s.p.Load().Entrance(a, n)
}
func (s *swapRules) Owns(a [32]byte, x netip.Addr) bool { return s.p.Load().Owns(a, x) }

// A packet costs lookups, not a walk of the ingress tree: the answer for every
// (app, node) is computed once for the snapshot.
func TestStateRulesEntranceDoesNotWalkTheTreePerPacket(t *testing.T) {
	const apps = 300
	grants, err := permit.NewPortBook([32]byte{1}).Grant(permit.PortPermit{Tenant: "team", Node: "node-a", Lo: 20000, Hi: 20000 + apps}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ops []tree.Op
	var list []control.VirtualApp
	for i := 0; i < apps; i++ {
		name := fmt.Sprintf("vpn%d", i)
		v, _ := json.Marshal(tree.RoutableValue{Kind: tree.PointUDP, Routable: &tree.RoutableRef{Kind: "ingress/vpn:v1", Resolved: "ingress/vpn:v1", Config: []byte(`{"App":"` + name + `","Sources":["10.0.0.0/8"]}`)}})
		ops = append(ops, tree.Op{Op: tree.OpRoutableSet, Address: fmt.Sprintf("udp://node-a:%d", 20000+i), Value: v})
		list = append(list, control.VirtualApp{Tenant: "team", App: name, Gateways: []string{"node-a"}, Anchors: []string{"node-m"}})
	}
	r, err := tree.Apply(tree.Tree{}, tree.Actor{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "team"}, Ports: grants, VPN: allOK{}}, ops, 1)
	if err != nil {
		t.Fatal(err)
	}
	rules := NewStateRules(Committed{Tree: r.Tree, Ports: grants, Apps: control.VirtualApps{Apps: list},
		NodeOf: func(k sfcp.Identity) (string, bool) { return "node-a", k == gA }})
	id := AppID("team", "vpn299")
	if rules.Entrance(id, gA) != "" || rules.Entrance(AppID("team", "vpn0"), gA) != "" {
		t.Fatal("a served entrance is refused")
	}
	if n := testing.AllocsPerRun(1000, func() { rules.Entrance(id, gA) }); n != 0 {
		t.Fatalf("a packet's entrance check allocates %v times", n)
	}
	start := time.Now()
	for i := 0; i < 100000; i++ {
		rules.Entrance(id, gA)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("100000 checks took %v", d)
	}
}

// The way back is judged like the way in: a revoked entrance gets no more
// downstream traffic and is forgotten; the node's own entrance stays exempt.
func TestAnchorReturnStopsForARevokedEntrance(t *testing.T) {
	id := AppID("team", "vpn")
	swap := newSwap(NewStateRules(committed(t, true, "node-a")))
	i, l := &inj{}, &link{}
	self := sfcp.Identity{7}
	a := NewAnchor(self, swap, i, l)
	user := netip.MustParseAddr("10.9.0.5")
	a.Handle(gA, sfcp.IngressVPNUp, id, v4(user, cont, 8, 17))
	back := v4(cont, user, 8, 17)
	if _, ok := a.Return(id, back); !ok {
		t.Fatal("a permitted entrance gets no downstream traffic")
	}
	swap.set(NewStateRules(committed(t, false, "node-a")))
	if _, ok := a.Return(id, back); ok || len(l.sent) != 1 {
		t.Fatalf("downstream traffic went to a revoked entrance (%d sent)", len(l.sent))
	}
	if _, ok := a.Entrance(id, user); ok {
		t.Fatal("a revoked entrance is still remembered")
	}
	// this node's own entrance needs no permit
	a.HandleLocal(self, id, v4(user, cont, 8, 17))
	if _, ok := a.Return(id, back); !ok || l.sent[len(l.sent)-1].to != self {
		t.Fatal("the local entrance lost its way back")
	}
}

// One refused member must not share its log line with a good entrance.
func TestEntranceLogKeysAreOnePerSender(t *testing.T) {
	if entranceLogKey(gA) == entranceLogKey(gB) {
		t.Fatal("two senders share a log key")
	}
	if entranceLogKey(gA) != entranceLogKey(gA) {
		t.Fatal("a sender's key is not stable")
	}
}
