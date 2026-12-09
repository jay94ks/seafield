// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// forceRetiredB is the runtime fixture with server b force removed (retired,
// its removal job settled).
func forceRetiredB(t *testing.T) (Directory, ed25519.PrivateKey, ed25519.PrivateKey) {
	t.Helper()
	d, ak, bk := runtimeMembers(t)
	topology, _ := d.Topology()
	b, _ := topology.Node("b")
	probe := lifecycle.RemovalProbe{Schema: 1, Cluster: d.Cluster, Node: "b", Operation: "force-b", Target: memberKey(bk), Observer: memberKey(ak), Epoch: topology.Epoch(), Expected: b.Revision, ConfigurationIndex: 14, RootRevision: 7, StartedAt: 10, FinishedAt: 13, Challenge: [32]byte{1}}
	probe.Signature = ed25519.Sign(ak, lifecycle.RemovalProbeBytes(probe))
	n, err := d.BeginForceRemoval("b", "force-b", b.Revision, topology.Epoch(), json.RawMessage(`{"original":"force-b"}`), probe)
	d = checked(t, n, err)
	n, err = d.DispatchRemoval("force-b", d.Revision, 14, memberKey(ak))
	d = checked(t, n, err)
	topology, _ = d.Topology()
	c := topology.Configuration()
	c.Index = 15
	c.Members = c.Members[:1]
	n, err = d.InstallConfiguration(c)
	d = checked(t, n, err)
	if _, gone := d.GonePhase("b"); !gone {
		t.Fatal("b is not gone")
	}
	return d, ak, bk
}

// A removed server's name is free at once: a new server takes it under a
// new id, and the old server keeps its id, keys and records
// (devel/design/node-internal-id.md).
func TestRemovedNameIsTakenUnderANewID(t *testing.T) {
	d, ak, oldKey := forceRetiredB(t)
	if id, live := d.Live("b"); live || id != "" {
		t.Fatal("a removed server still holds its name", id)
	}
	b2, b2k := testPeer("b2", 24, false)
	b2.Name = "b"
	n, err := d.Invite(b2, "join-b2", nil)
	d = checked(t, n, err)
	if id, live := d.Live("b"); !live || id != "b2" || d.Name("b") != "b" || d.Name("b2") != "b" {
		t.Fatal("the name does not lead to the new server", id)
	}
	if _, gone := d.GonePhase("b"); !gone {
		t.Fatal("the old server came back")
	}
	if !d.ResourceKeyForNode("b", memberKey(oldKey)) || !d.HistoricalMemberKey(memberKey(oldKey)) || d.MemberKey(memberKey(oldKey)) || !d.ReplicationKey(memberKey(b2k)) {
		t.Fatal("the old key lost its history or kept authority")
	}
	if _, found := d.NodeOperation("force-b"); !found {
		t.Fatal("the old server's removal history is gone")
	}
	// No id, join id or key is given twice.
	for _, again := range []struct {
		id, join string
		seed     byte
	}{{"b", "join-x", 30}, {"x", "join-b2", 31}, {"x", "join-x", 22}} {
		p, _ := testPeer(again.id, again.seed, false)
		p.Name = "other"
		if _, err := d.Invite(p, again.join, nil); err == nil {
			t.Fatal("given twice", again)
		}
	}
	// A second live server cannot take the name.
	p, _ := testPeer("c", 32, false)
	p.Name = "b"
	if _, err := d.Invite(p, "join-c", nil); err == nil {
		t.Fatal("two live servers share a name")
	}
	d = dispatch(t, d, "b2", ak, 20)
	d = observe(t, d, "b2", 22, b2)
	installed(t, d, "b2", b2k, 22)
}

// A drain row of a removed server never holds its name.
func TestDrainedThenRemovedNameIsTakenAgain(t *testing.T) {
	d, _, _ := forceRetiredB(t)
	d.Drains = append(d.Drains, Drain{Node: "b", Operation: "drain-b", Pending: 1, Origin: json.RawMessage(`{}`), Plan: json.RawMessage(`{}`)})
	b2, _ := testPeer("b2", 24, false)
	b2.Name = "b"
	if _, err := d.Invite(b2, "join-b2", nil); err != nil {
		t.Fatal("a removed server's drain held its name:", err)
	}
}

func TestMemberNameInUseIsNotTaken(t *testing.T) {
	d, _, _ := runtimeMembers(t)
	b2, _ := testPeer("b", 24, false)
	if n, err := d.Invite(b2, "join-b2", nil); err == nil {
		t.Fatal("a joined server's name was taken", n.Entries)
	}
}

// A name resolves to its live server, else to the latest server of that
// name that left; an id resolves to itself.
func TestResolveNamesAndIDs(t *testing.T) {
	d, _, _ := forceRetiredB(t)
	if id, ok := d.Resolve("b"); !ok || id != "b" {
		t.Fatal("a removed server's name does not lead to it", id)
	}
	b2, _ := testPeer("b2", 24, false)
	b2.Name = "b"
	n, err := d.Invite(b2, "join-b2", nil)
	d = checked(t, n, err)
	if id, ok := d.Resolve("b"); !ok || id != "b2" {
		t.Fatal("the name does not lead to the live server", id)
	}
	if id, ok := d.Resolve("b2"); !ok || id != "b2" {
		t.Fatal("an id does not lead to itself", id)
	}
	if _, ok := d.Resolve("nobody"); ok {
		t.Fatal("an unknown name resolved")
	}
}
