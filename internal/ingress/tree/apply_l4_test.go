// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/permit"
)

type l4Routable struct{ kind Kind }

func (r l4Routable) Kind() Kind { return r.kind }
func (r l4Routable) Compile(json.RawMessage, []ChildRef, bool) (Handler, []string, error) {
	return nil, nil, nil
}

func init() {
	Register(l4Routable{Kind{Module: "ingress", Name: "tcp", Tag: 1}})
	Register(l4Routable{Kind{Module: "ingress", Name: "udp", Tag: 1}})
	Register(l4Routable{Kind{Module: "ingress", Name: "tls-passthrough", Tag: 1}})
}

func l4Grants(t *testing.T) permit.PortBook {
	t.Helper()
	b := permit.NewPortBook([32]byte{1})
	b, err := b.Grant(permit.PortPermit{Tenant: "team", Node: "node-b", Lo: 5400, Hi: 5500}, b.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func l4Actor(t *testing.T, notes *[]string) Actor {
	a := team
	a.Ports = l4Grants(t)
	a.Note = func(s string) { *notes = append(*notes, s) }
	return a
}

func seatOp(op, address, kind string) Op {
	return Op{Op: op, Address: address, Value: mustJSON(RoutableValue{Kind: kind, Routable: &RoutableRef{Kind: "ingress/" + kind + ":v1", Resolved: "ingress/" + kind + ":v1"}})}
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestL4SeatNeedsThePortGrant(t *testing.T) {
	var notes []string
	actor := l4Actor(t, &notes)
	tr := must(t, Tree{}, actor, seatOp(OpRoutableSet, "tcp://node-b:5432", PointTCP))
	if len(tr.Points) != 1 {
		t.Fatal(tr.Points)
	}
	for _, p := range tr.Points {
		if p.Kind != PointTCP || p.Owner.Tenant != "team" || p.Routable == nil || !p.Address.L4() {
			t.Fatal(p)
		}
	}
	if err := Validate(tr); err != nil {
		t.Fatal("a stored seat does not validate:", err)
	}
	if len(notes) != 0 {
		t.Fatal(notes)
	}
	// Outside the grant: a fixed refusal, the detail in the note.
	notes = nil
	for _, c := range [][2]string{{"port", "tcp://node-b:5501"}, {"node", "tcp://node-c:5432"}} {
		name, addr := c[0], c[1]
		_, err := Apply(Tree{}, actor, []Op{seatOp(OpRoutableSet, addr, PointTCP)}, 1)
		if CodeOf(err) != CodePortNotPermitted {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), "5400") {
			t.Fatalf("%s: the refusal names the grant: %v", name, err)
		}
	}
	if len(notes) != 2 || !strings.Contains(notes[0], "team") || !strings.Contains(notes[0], "5400-5500") {
		t.Fatal(notes)
	}
	// Another tenant, an admin without a tenant and no grants at all.
	other := Actor{Owner: Owner{Kind: OwnerTenant, Tenant: "shop"}, Ports: l4Grants(t)}
	if _, err := Apply(Tree{}, other, []Op{seatOp(OpRoutableSet, "tcp://node-b:5432", PointTCP)}, 1); CodeOf(err) != CodePortNotPermitted {
		t.Fatal(err)
	}
	cluster := admin
	cluster.Ports = l4Grants(t)
	if _, err := Apply(Tree{}, cluster, []Op{seatOp(OpRoutableSet, "tcp://node-b:5432", PointTCP)}, 1); CodeOf(err) != CodeNotOwner {
		t.Fatal(err)
	}
	if _, err := Apply(Tree{}, team, []Op{seatOp(OpRoutableSet, "tcp://node-b:5432", PointTCP)}, 1); CodeOf(err) != CodePortNotPermitted {
		t.Fatal("no book, no grant:", err)
	}
}

// The seat is (node, protocol, port), and its kind must be its protocol's.
func TestL4SeatKindMustMatchTheProtocol(t *testing.T) {
	var notes []string
	actor := l4Actor(t, &notes)
	for name, op := range map[string]Op{
		"a udp point at a tcp seat":  seatOp(OpRoutableSet, "tcp://node-b:5432", PointUDP),
		"a host point at a tcp seat": {Op: OpRoutableSet, Address: "tcp://node-b:5432", Value: mustJSON(RoutableValue{Kind: PointHost})},
		"a tcp point at a host":      seatOp(OpRoutableSet, "a.example.com", PointTCP),
	} {
		if _, err := Apply(Tree{}, actor, []Op{op}, 1); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	// ingress/udp on a tcp seat is a Validate refusal, in the same change.
	bad := Op{Op: OpRoutableSet, Address: "tcp://node-b:5432", Value: mustJSON(RoutableValue{Kind: PointTCP, Routable: &RoutableRef{Kind: "ingress/udp:v1", Resolved: "ingress/udp:v1"}})}
	if r, err := Apply(Tree{}, actor, []Op{bad}, 1); err == nil {
		if Validate(r.Tree) == nil {
			t.Error("a tcp seat serving ingress/udp was stored")
		}
	}
	// tcp/5432 and udp/5432 are two seats of one tenant.
	tr := must(t, Tree{}, actor, seatOp(OpRoutableSet, "tcp://node-b:5432", PointTCP), seatOp(OpRoutableSet, "udp://node-b:5432", PointUDP))
	if len(tr.Points) != 2 || Validate(tr) != nil {
		t.Fatal(tr.Points)
	}
}

// A seat is its tenant's: another tenant cannot take it, and a revoked grant
// does not strand it (editing and removing need no grant).
func TestL4SeatOwnershipAndRevocation(t *testing.T) {
	var notes []string
	actor := l4Actor(t, &notes)
	slot := Op{Op: OpSlotAdd, Address: "tcp://node-b:5432", Value: mustJSON(SlotValue{Kind: SlotBalance})}
	tr := must(t, Tree{}, actor, seatOp(OpRoutableSet, "tcp://node-b:5432", PointTCP), slot)
	if len(tr.Slots) != 1 {
		t.Fatal(tr.Slots)
	}
	if err := Validate(tr); err != nil {
		t.Fatal(err)
	}
	// The grant is revoked: the same tenant still removes its slot and seat.
	revoked := team
	revoked.Ports = permit.NewPortBook([32]byte{1})
	for _, op := range []Op{{Op: OpSlotRemove, Address: "tcp://node-b:5432"}, {Op: OpRoutableSet, Address: "tcp://node-b:5432", Value: mustJSON(RoutableValue{Kind: PointTCP})}} {
		r, err := Apply(tr, revoked, []Op{op}, 2)
		if err != nil {
			t.Fatal(op.Op, err)
		}
		tr = r.Tree
	}
	if len(tr.Slots) != 0 || len(tr.Points) != 0 {
		t.Fatal(tr.Slots, tr.Points)
	}
	// Another tenant with its own grant on the same seat is refused.
	tr = must(t, Tree{}, actor, seatOp(OpRoutableSet, "tcp://node-b:5432", PointTCP), slot)
	thief := Actor{Owner: Owner{Kind: OwnerTenant, Tenant: "shop"}}
	if _, err := Apply(tr, thief, []Op{{Op: OpSlotRemove, Address: "tcp://node-b:5432"}}, 2); CodeOf(err) != CodeNotOwner {
		t.Fatal(err)
	}
}
