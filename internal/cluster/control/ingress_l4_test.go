// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

var l4TCP, l4UDP = buildinfo.IngressTCPV1, buildinfo.IngressUDPV1

func l4Fixture(t *testing.T) *backupCoreFixture {
	t.Helper()
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	return f
}

func seatChange(t *testing.T, address, kind string) IngressTreeChange {
	t.Helper()
	ref := &tree.RoutableRef{Kind: "ingress/" + kind + ":v1", Resolved: "ingress/" + kind + ":v1"}
	return IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpRoutableSet, address, tree.RoutableValue{Kind: kind, Routable: ref})}}
}

func (f *backupCoreFixture) ingressCommand(t *testing.T, id string, expected uint64, v IngressTreeChange) state.Command {
	t.Helper()
	cmd := f.portPermitCommandOn(id, IngressTreeChangeAction, expected, v)
	need, err := IngressChangeFeatures(v)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Features = need
	return cmd
}

// A tenant makes a tcp seat only where an administrator granted it the
// port; the refusal text is fixed and the detail is in the explain text.
func TestIngressTreeAdmitsAnL4SeatByPortPermit(t *testing.T) {
	f := l4Fixture(t)
	seat := "tcp://node-a:5432"
	refuse := f.ingressCommand(t, "l4-1", 0, seatChange(t, seat, tree.PointTCP))
	_, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, refuse, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || r.Code != state.NotMet || r.Reason != "ingress: no port grant covers this seat" {
		t.Fatal(r, err)
	}
	why := f.p.ExplainIngressTree(f.s, refuse)
	if !strings.Contains(why, "tenant") || !strings.Contains(why, "node-a") || !strings.Contains(why, "5432") || !strings.Contains(why, "no port grant") {
		t.Fatal("the explanation names tenant, node, port and what was checked:", why)
	}

	f.apply("l4-2", GrantPortPermitAction, 0, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 5400, Hi: 5500}, state.Applied)
	if why = f.p.ExplainIngressTree(f.s, f.ingressCommand(t, "l4-3", 0, seatChange(t, seat, tree.PointTCP))); !strings.Contains(why, "applies") {
		t.Fatal("a granted seat applies:", why)
	}
	if why = f.p.ExplainIngressTree(f.s, f.ingressCommand(t, "l4-3b", 0, seatChange(t, "tcp://node-a:5501", tree.PointTCP))); !strings.Contains(why, "5400-5500") {
		t.Fatal("the grants checked are listed:", why)
	}
	f.applyWithFeatures("l4-4", IngressTreeChangeAction, 0, seatChange(t, "tcp://node-a:5432", tree.PointTCP), state.Applied, l4TCP, l4UDP)
	// A stored tree with an L4 seat reads back: Validate runs on it too.
	b, err := f.p.IngressTree(f.s)
	if err != nil || len(b.Tree.Points) != 1 {
		t.Fatal(b, err)
	}
	// Outside the granted range, another node and another protocol's kind.
	f.applyWithFeatures("l4-5", IngressTreeChangeAction, 1, seatChange(t, "tcp://node-a:5501", tree.PointTCP), state.NotMet, l4TCP, l4UDP)
	f.applyWithFeatures("l4-6", IngressTreeChangeAction, 1, seatChange(t, "tcp://node-z:5432", tree.PointTCP), state.NotMet, l4TCP, l4UDP)
	f.applyWithFeatures("l4-7", IngressTreeChangeAction, 1, seatChange(t, "udp://node-a:5432", tree.PointTCP), state.Invalid, l4TCP, l4UDP)
	// Revoking the grant leaves the seat; the tenant can still remove it.
	f.apply("l4-8", RevokePortPermitAction, 1, PortPermitChange{Tenant: "tenant", Node: "node-a", Lo: 5400, Hi: 5500}, state.Applied)
	if b, err = f.p.IngressTree(f.s); err != nil || len(b.Tree.Points) != 1 {
		t.Fatal("the seat stays after a revoke:", b, err)
	}
	remove := IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpRoutableSet, "tcp://node-a:5432", tree.RoutableValue{Kind: tree.PointTCP})}}
	f.applyWithFeatures("l4-9", IngressTreeChangeAction, b.Roots["tenant"], remove, state.Applied, l4TCP, l4UDP)
	if b, err = f.p.IngressTree(f.s); err != nil || len(b.Tree.Points) != 0 {
		t.Fatal(b, err)
	}
}

// A stored tree is checked on every read: a seat whose point kind or Routable
// kind does not match its protocol is a catalog error, not served.
func TestStoredTreeRefusesAMismatchedL4Seat(t *testing.T) {
	seat := tree.Address{Node: "node-a", Proto: tree.ProtoTCP, Ports: []uint16{5432}, Path: "/"}
	id := tree.PointID(tree.PointTCP, seat)
	good := tree.Point{ID: id, Kind: tree.PointTCP, Address: seat, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "tenant"}, Pinned: true, Routable: &tree.RoutableRef{Kind: "ingress/tcp:v1", Resolved: "ingress/tcp:v1"}}
	for name, mutate := range map[string]func(p *tree.Point){
		"udp kind on a tcp seat": func(p *tree.Point) {
			p.Routable = &tree.RoutableRef{Kind: "ingress/udp:v1", Resolved: "ingress/udp:v1"}
		},
		"no kind on a seat": func(p *tree.Point) { p.Routable = nil },
		"point kind udp":    func(p *tree.Point) { p.Kind = tree.PointUDP },
	} {
		g := l4Fixture(t)
		book := IngressTreeState{Revision: 1, Roots: map[string]uint64{"tenant": 1}, Tree: tree.Tree{Points: map[string]tree.Point{}, Slots: map[string]tree.Slot{}}}
		p := good
		mutate(&p)
		book.Tree.Points[id] = p
		g.setIngressTree(t, book)
		if _, err := g.p.IngressTree(g.s); err == nil {
			t.Errorf("%s: the stored tree was served", name)
		}
	}
	f := l4Fixture(t)
	book := IngressTreeState{Revision: 1, Roots: map[string]uint64{"tenant": 1}, Tree: tree.Tree{Points: map[string]tree.Point{id: good}, Slots: map[string]tree.Slot{}}}
	f.setIngressTree(t, book)
	if b, err := f.p.IngressTree(f.s); err != nil || len(b.Tree.Points) != 1 {
		t.Fatal("a good seat is served:", b, err)
	}
}

// A passthrough host needs no port permit: the tenant's own domain admits it
// like any host, the change names the feature, and one host on one port is
// either passed through or terminated.
func TestIngressTreeAdmitsTLSPassthroughByDomainOwnership(t *testing.T) {
	f := l4Fixture(t)
	pass := buildinfo.IngressPassthroughV1
	f.apply("pt-1", IngressTreeChangeAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, "example.com", tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "tenant"}})}}, state.Applied)
	ref := &tree.RoutableRef{Kind: "ingress/tls-passthrough:v1", Resolved: "ingress/tls-passthrough:v1"}
	lb := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "tenant", Name: "db", Service: "db", Port: 5432}}}}
	change := IngressTreeChange{Scope: "tenant", Ops: []tree.Op{
		ingressOp(t, tree.OpSlotAdd, "db.example.com:443", lb),
		ingressOp(t, tree.OpRoutableSet, "db.example.com:443", tree.RoutableValue{Kind: tree.PointPort, Routable: ref}),
	}}
	// Without the feature in the command the change is refused.
	f.apply("pt-2", IngressTreeChangeAction, 1, change, state.Invalid)
	f.applyWithFeatures("pt-3", IngressTreeChangeAction, 1, change, state.Applied, pass)
	b, err := f.p.IngressTree(f.s)
	if err != nil || len(b.Tree.Slots) != 1 || len(b.Tree.Points) < 2 {
		t.Fatal(b, err)
	}
	// The same host and port may not also be terminated here.
	term := IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, "db.example.com:443/api", lb)}}
	f.applyWithFeatures("pt-4", IngressTreeChangeAction, b.Roots["tenant"], term, state.ConditionFailed, pass)
}
