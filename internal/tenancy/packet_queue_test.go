// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/network"
)

// A TUN's queue is the lowest of the node-wide limit, the tenant's limit
// (the node-wide one when the tenant has none) and the network's own setting.
func TestPacketLimitsTakeTheLowest(t *testing.T) {
	f, q, _ := logicalFixture(t)
	scoped, _ := q.Limit("first", "node-a")
	scoped.PacketQueuePackets = 2
	q, err := q.Set(f.c, "admin", scoped.Revision, withoutRevision(scoped), f.n)
	if err != nil {
		t.Fatal(err)
	}
	owner := public(f.a)
	for _, tc := range []struct {
		tenant string
		set    *PacketQueue
		want   network.PacketLimits
	}{
		{"first", nil, network.PacketLimits{QueuePackets: 2, QueueBytes: 8192}},
		{"first", &PacketQueue{Packets: 1, Bytes: 100000}, network.PacketLimits{QueuePackets: 1, QueueBytes: 8192}},
		{"first", &PacketQueue{Packets: 9, Bytes: 4000}, network.PacketLimits{QueuePackets: 2, QueueBytes: 4000}},
		{"no-limit-here", nil, network.PacketLimits{QueuePackets: 4, QueueBytes: 8192}},
	} {
		got, ok := q.PacketLimits(tc.tenant, "node-a", owner, tc.set)
		if !ok || got != tc.want {
			t.Fatalf("%s %+v: %+v %v, want %+v", tc.tenant, tc.set, got, ok, tc.want)
		}
	}
	if _, ok := q.PacketLimits("first", "node-a", public(f.b), nil); ok {
		t.Fatal("a limit of another owner sized the queue")
	}
}

func withoutRevision(v NodeLimit) NodeLimit {
	v.Revision = 0
	return v
}

func TestNetworkPacketQueueCreateJoinAndSet(t *testing.T) {
	f, q, d := logicalFixture(t)
	over := copyTUN(d)
	over.PacketQueue = &PacketQueue{Packets: 5, Bytes: 4096}
	if _, err := f.n.CreateTUN(f.c, q, "admin", f.n.Revision(), over); !errors.Is(err, ErrPacketQueueOverLimit) || !errors.Is(err, ErrPolicy) {
		t.Fatal("a queue above the limit was created", err)
	}
	over.PacketQueue = &PacketQueue{Packets: 0, Bytes: 4096}
	if _, err := f.n.CreateTUN(f.c, q, "admin", f.n.Revision(), over); err == nil || errors.Is(err, ErrPacketQueueOverLimit) {
		t.Fatal("an invalid queue was not refused as invalid", err)
	}
	one := copyTUN(d)
	one.Members = one.Members[:1]
	one.PacketQueue = &PacketQueue{Packets: 3, Bytes: 4096}
	n, err := f.n.CreateTUN(f.c, q, "admin", f.n.Revision(), one)
	if err != nil {
		t.Fatal(err)
	}
	if got := n.AllNetworks()[0].PacketQueue; got == nil || *got != *one.PacketQueue {
		t.Fatalf("created with %+v", got)
	}
	if _, err := Decode(snapshotBytes(t, n)); err != nil {
		t.Fatal("a stored packet queue did not decode", err)
	}

	// The joiner takes the network's setting, checked on its own server.
	scoped, _ := q.Limit("first", "node-b")
	scoped.PacketQueuePackets = 2
	low, err := q.Set(f.c, "admin", scoped.Revision, withoutRevision(scoped), n)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = n.JoinTUN(f.c, low, "admin", n.Revision(), "first", "services", d.Members[1]); !errors.Is(err, ErrPacketQueueOverLimit) {
		t.Fatal("a server whose limit is lower joined", err)
	}
	joined, err := n.JoinTUN(f.c, q, "admin", n.Revision(), "first", "services", d.Members[1])
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range joined.AllNetworks() {
		if v.PacketQueue == nil || *v.PacketQueue != *one.PacketQueue {
			t.Fatalf("%s has %+v", v.Node, v.PacketQueue)
		}
	}

	set := &PacketQueue{Packets: 4, Bytes: 8000}
	if _, err = joined.SetPacketQueue(f.c, q, "admin", joined.Revision()+1, "first", "services", set); !errors.Is(err, access.ErrConflict) {
		t.Fatal("a stale revision set the queue", err)
	}
	if _, err = joined.SetPacketQueue(f.c, q, "nobody", joined.Revision(), "first", "services", set); !errors.Is(err, access.ErrDenied) {
		t.Fatal("an unauthorized actor set the queue", err)
	}
	if _, err = joined.SetPacketQueue(f.c, q, "admin", joined.Revision(), "first", "services", one.PacketQueue); !errors.Is(err, access.ErrConflict) {
		t.Fatal("the current value was set again", err)
	}
	if _, err = joined.SetPacketQueue(f.c, q, "admin", joined.Revision(), "first", "services", &PacketQueue{Packets: 4, Bytes: 9000}); !errors.Is(err, ErrPacketQueueOverLimit) {
		t.Fatal("a queue above the limit was set", err)
	}
	if _, err = joined.SetPacketQueue(f.c, q, "admin", joined.Revision(), "", SystemNetwork, set); err == nil {
		t.Fatal("the system network took a queue")
	}
	before := joined.AllNetworks()
	changed, err := joined.SetPacketQueue(f.c, q, "admin", joined.Revision(), "first", "services", set)
	if err != nil {
		t.Fatal(err)
	}
	if changed.Revision() == joined.Revision() {
		t.Fatal("the networks revision did not move")
	}
	for i, v := range changed.AllNetworks() {
		if v.PacketQueue == nil || *v.PacketQueue != *set || v.Revision != before[i].Revision || v.Generation != before[i].Generation {
			t.Fatalf("set %+v (before %+v)", v, before[i])
		}
	}
	src, _ := joined.TUNSources("first", "services")
	dst, _ := changed.TUNSources("first", "services")
	if src[0].Bridge.Network != dst[0].Bridge.Network {
		t.Fatal("the queue changed the native sources")
	}

	// A planned change keeps the setting whatever its target says.
	v := changed.AllNetworks()[0]
	target := v
	target.PacketQueue = nil
	target.Generation, target.Revision = 0, 0
	planned, err := changed.PlanChange(f.c, "admin", "first", v.ID, "chg", v.Revision, target)
	if err != nil {
		t.Fatal(err)
	}
	if ch, ok := planned.Change("first", v.ID); !ok || ch.Target.PacketQueue == nil || *ch.Target.PacketQueue != *set {
		t.Fatalf("the change target lost the queue: %+v", ch.Target.PacketQueue)
	}
	if _, err = planned.SetPacketQueue(f.c, q, "admin", planned.Revision(), "first", "services", nil); err == nil {
		t.Fatal("the queue changed during a change")
	}

	cleared, err := changed.SetPacketQueue(f.c, q, "admin", changed.Revision(), "first", "services", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range cleared.AllNetworks() {
		if v.PacketQueue != nil {
			t.Fatalf("%s kept %+v", v.Node, v.PacketQueue)
		}
	}
}
