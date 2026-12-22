// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

func TestNetworkTransitValues(t *testing.T) {
	good := []*NetworkTransit{nil, {Mode: TransitAuto}, {Mode: TransitExit, Exits: []string{"node-a"}}, {Mode: TransitExit, Exits: []string{"node-b", "node-a"}}}
	for _, v := range good {
		if !v.valid() {
			t.Fatalf("%+v is refused", v)
		}
	}
	bad := []*NetworkTransit{{}, {Mode: "off"}, {Mode: TransitAuto, Exits: []string{"node-a"}}, {Mode: TransitExit},
		{Mode: TransitExit, Exits: []string{"node-a", "node-a"}}, {Mode: TransitExit, Exits: []string{"Bad Name"}},
		{Mode: TransitExit, Exits: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}}}
	for _, v := range bad {
		if v.valid() {
			t.Fatalf("%+v is accepted", v)
		}
	}
}

// The setting is the network's, the same on every member: a joiner takes it,
// a planned change keeps it whatever its target says, only SetTransit changes
// it (with ManageNetwork on every member), and a network in a change, the
// system network or the same value are refused.
func TestNetworkTransitSetJoinAndKeep(t *testing.T) {
	f, q, d := logicalFixture(t)
	one := copyTUN(d)
	one.Members = one.Members[:1]
	n, err := f.n.CreateTUN(f.c, q, "admin", f.n.Revision(), one)
	if err != nil {
		t.Fatal(err)
	}
	set := &NetworkTransit{Mode: TransitExit, Exits: []string{"node-b", "node-a"}}
	if _, err = n.SetTransit(f.c, "nobody", n.Revision(), "first", "services", set); !errors.Is(err, access.ErrDenied) {
		t.Fatal("an unauthorized actor set the relay setting", err)
	}
	if _, err = n.SetTransit(f.c, "admin", n.Revision()+1, "first", "services", set); !errors.Is(err, access.ErrConflict) {
		t.Fatal("a stale revision set the relay setting", err)
	}
	if _, err = n.SetTransit(f.c, "admin", n.Revision(), "first", "services", &NetworkTransit{Mode: TransitExit}); !errors.Is(err, ErrPolicy) {
		t.Fatal("an exit mode without exits was set", err)
	}
	if _, err = n.SetTransit(f.c, "admin", n.Revision(), "", SystemNetwork, set); err == nil {
		t.Fatal("the system network took a relay setting")
	}
	if _, err = n.SetTransit(f.c, "admin", n.Revision(), "first", "services", nil); !errors.Is(err, access.ErrConflict) {
		t.Fatal("turning off an off setting changed something", err)
	}
	changed, err := n.SetTransit(f.c, "admin", n.Revision(), "first", "services", set)
	if err != nil {
		t.Fatal(err)
	}
	if changed.Revision() == n.Revision() {
		t.Fatal("the networks revision did not move")
	}
	if _, err = changed.SetTransit(f.c, "admin", changed.Revision(), "first", "services", set); !errors.Is(err, access.ErrConflict) {
		t.Fatal("the current value was set again", err)
	}
	if _, err = Decode(snapshotBytes(t, changed)); err != nil {
		t.Fatal("a stored relay setting did not decode", err)
	}
	// The setting held by the network is its own copy.
	set.Exits[0] = "changed"
	if got := changed.AllNetworks()[0].Transit; got == nil || got.Exits[0] != "node-b" {
		t.Fatalf("the stored setting follows the caller's value: %+v", got)
	}
	// A joiner takes it.
	joined, err := changed.JoinTUN(f.c, q, "admin", changed.Revision(), "first", "services", d.Members[1])
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range joined.AllNetworks() {
		if v.Transit == nil || v.Transit.Mode != TransitExit || v.Transit.Exits[0] != "node-b" {
			t.Fatalf("%s has %+v", v.Node, v.Transit)
		}
	}
	// A planned change keeps it whatever its target says.
	v := joined.AllNetworks()[0]
	target := v
	target.Transit = nil
	target.Generation, target.Revision = 0, 0
	planned, err := joined.PlanChange(f.c, "admin", "first", v.ID, "chg", v.Revision, target)
	if err != nil {
		t.Fatal(err)
	}
	if ch, ok := planned.Change("first", v.ID); !ok || ch.Target.Transit == nil || ch.Target.Transit.Mode != TransitExit {
		t.Fatalf("the change target lost the relay setting: %+v", ch.Target.Transit)
	}
	if _, err = planned.SetTransit(f.c, "admin", planned.Revision(), "first", "services", nil); err == nil {
		t.Fatal("the relay setting changed during a change")
	}
	off, err := joined.SetTransit(f.c, "admin", joined.Revision(), "first", "services", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range off.AllNetworks() {
		if v.Transit != nil {
			t.Fatal("the setting was not turned off", v.Node)
		}
	}
}
