// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// Probe failures and SDK configurations are injected facts, not real network
// silence, native stop, or a writable Volume fence.
func TestForceRetirementPreservesUnknownAndNeverAssertsNativeClosure(t *testing.T) {
	d, ak, bk := runtimeMembers(t)
	topology, _ := d.Topology()
	b, _ := topology.Node("b")
	probe := lifecycle.RemovalProbe{Schema: 1, Cluster: d.Cluster, Node: "b", Operation: "force-b", Target: memberKey(bk), Observer: memberKey(ak), Epoch: topology.Epoch(), Expected: b.Revision, ConfigurationIndex: 14, RootRevision: 7, StartedAt: 10, FinishedAt: 13, Challenge: [32]byte{1}}
	probe.Signature = ed25519.Sign(ak, lifecycle.RemovalProbeBytes(probe))
	origin := json.RawMessage(`{"original":"force-b"}`)
	n, err := d.BeginForceRemoval("b", "force-b", b.Revision, topology.Epoch(), origin, probe)
	d = checked(t, n, err)
	status, _ := d.NodeView("b")
	if status.Node.Phase != lifecycle.Retiring || status.Node.Closure != nil || status.Node.Retirement == nil || status.AdmitsWork {
		t.Fatal("logical retirement fabricated native closure")
	}
	if _, gone := d.GonePhase("b"); gone {
		t.Fatal("a retiring server already counted as gone")
	}
	if _, err = d.ObserveNode(runtimeNodeProof(t, d, "b", bk)); err == nil {
		t.Fatal("force removal accepted a synthetic normal closure")
	}
	n, err = d.DispatchRemoval("force-b", d.Revision, 14, memberKey(ak))
	d = checked(t, n, err)
	original, _ := d.NodeOperation("force-b")
	n, err = d.UnknownRemoval("force-b", d.Revision)
	d = checked(t, n, err)
	unknown, _ := d.NodeOperation("force-b")
	if unknown.Job.Pending.Phase != reconcile.RecoveryRequired || unknown.Job.Pending.Target != original.Job.Pending.Target || unknown.Job.Pending.ID != original.Job.Pending.ID {
		t.Fatal("force removal lost original unknown")
	}
	n, err = d.DispatchRemoval("force-b", d.Revision, 14, memberKey(ak))
	assertRejected(t, d, n, err)
	topology, _ = d.Topology()
	c := topology.Configuration()
	c.Index = 15
	c.Members = c.Members[:1]
	n, err = d.InstallConfiguration(c)
	d = checked(t, n, err)
	status, _ = d.NodeView("b")
	finished, _ := d.NodeOperation("force-b")
	if status.Node.Phase != lifecycle.Retired || status.Node.Closure != nil || status.Node.Retirement == nil || finished.Job.Pending != nil || !bytes.Equal(finished.Origin, original.Origin) || d.MemberKey(memberKey(bk)) || d.ReplicationKey(memberKey(bk)) || !d.HistoricalMemberKey(memberKey(bk)) {
		t.Fatal("retired identity leaked current authority or lost original history")
	}
	if phase, gone := d.GonePhase("b"); !gone || phase != lifecycle.Retired || !d.Gone("b") {
		t.Fatal("a retired server is not gone; status views would still wait for it")
	}
	if _, gone := d.GonePhase("a"); gone {
		t.Fatal("an active server counted as gone")
	}
	topology, _ = d.Topology()
	n, err = d.RotateNodeOperations(topology.Revision(), topology.Epoch())
	d = checked(t, n, err)
	if _, found := d.NodeOperation("force-b"); !found {
		t.Fatal("rotation forgot logical retirement evidence")
	}
	// The retired server's address is free again, but not while a
	// network member still uses it; its leftover members keep checking
	// against it.
	gone, _ := d.Entry("b")
	if a := d.ServerAddresses()["b"]; a != gone.Address || a != netip.MustParseAddr("10.254.240.2") {
		t.Fatal("retired server address", a)
	}
	peer, _ := testPeer("c", 3, false)
	if n, err := d.Invite(peer, "join-c", map[netip.Addr]bool{gone.Address: true}); err != nil {
		t.Fatal(err)
	} else if e, _ := n.Entry("c"); e.Address == gone.Address {
		t.Fatal("an address a network still uses was handed out", e.Address)
	}
	if n, err := d.Invite(peer, "join-c", nil); err != nil {
		t.Fatal(err)
	} else if e, _ := n.Entry("c"); e.Address != gone.Address {
		t.Fatal("a free address was not reused", e.Address)
	}
}

func TestForceRetirementRequiresExactSignedProbeAndRespondingNodeRefuses(t *testing.T) {
	d, ak, bk := runtimeMembers(t)
	topology, _ := d.Topology()
	b, _ := topology.Node("b")
	base := lifecycle.RemovalProbe{Schema: 1, Cluster: d.Cluster, Node: "b", Operation: "force-b", Target: memberKey(bk), Observer: memberKey(ak), Epoch: topology.Epoch(), Expected: b.Revision, ConfigurationIndex: 14, StartedAt: 10, FinishedAt: 13, Challenge: [32]byte{1}}
	for _, mutate := range []func(*lifecycle.RemovalProbe){func(p *lifecycle.RemovalProbe) { p.Responding = true }, func(p *lifecycle.RemovalProbe) { p.Target = memberKey(ak) }, func(p *lifecycle.RemovalProbe) { p.Operation = "other" }, func(p *lifecycle.RemovalProbe) { p.ConfigurationIndex++ }, func(p *lifecycle.RemovalProbe) { p.Observer = memberKey(bk) }, func(p *lifecycle.RemovalProbe) { p.Challenge = [32]byte{} }} {
		p := base
		mutate(&p)
		p.Signature = ed25519.Sign(ak, lifecycle.RemovalProbeBytes(p))
		n, err := d.BeginForceRemoval("b", "force-b", b.Revision, topology.Epoch(), json.RawMessage(`{}`), p)
		assertRejected(t, d, n, err)
	}
}

// A retired node keeps its adoption row (the record is history), but
// ActiveAdoptions leaves it out so the old node it was bound to can be adopted
// again by its replacement.
func TestActiveAdoptionsSkipGoneNodes(t *testing.T) {
	d, ak, bk := runtimeMembers(t)
	row := NodeAdoption{ExportDigest: "ab", OldID: "node-old", OldRevision: 3, Origin: []byte(`{"request":"adopt"}`)}
	n, err := d.SetAdoption("b", row, false)
	d = checked(t, n, err)
	if got := d.ActiveAdoptions(); len(got) != 1 || got[0].Node != "b" {
		t.Fatal("a joined node's adoption is not active", got)
	}
	topology, _ := d.Topology()
	b, _ := topology.Node("b")
	probe := lifecycle.RemovalProbe{Schema: 1, Cluster: d.Cluster, Node: "b", Operation: "force-b", Target: memberKey(bk), Observer: memberKey(ak), Epoch: topology.Epoch(), Expected: b.Revision, ConfigurationIndex: 14, RootRevision: 7, StartedAt: 10, FinishedAt: 13, Challenge: [32]byte{1}}
	probe.Signature = ed25519.Sign(ak, lifecycle.RemovalProbeBytes(probe))
	n, err = d.BeginForceRemoval("b", "force-b", b.Revision, topology.Epoch(), json.RawMessage(`{"original":"force-b"}`), probe)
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
	if _, kept := d.Adoption("b"); !kept {
		t.Fatal("the adoption record of a retired node was dropped")
	}
	if got := d.ActiveAdoptions(); len(got) != 0 {
		t.Fatal("a retired node's adoption is still active", got)
	}
}
