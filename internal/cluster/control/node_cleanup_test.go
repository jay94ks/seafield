// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// retireForTest force-removes node from the committed members the way the
// membership core does (probe, dispatch, installed configuration without
// it), written as the members checkpoint.
func retireForTest(t *testing.T, f *backupCoreFixture, node string) {
	t.Helper()
	d, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if d.Runtime == nil {
		c := lifecycle.Configuration{Index: 20}
		for _, e := range d.Entries {
			if membership.FullMember(e) {
				key, _ := identity.ParseKey(e.CurrentPeer().Key)
				c.Members = append(c.Members, lifecycle.Member{ID: e.Peer.ID, Key: key, Voter: e.Peer.Voter})
			}
		}
		slices.SortFunc(c.Members, func(a, b lifecycle.Member) int { return strings.Compare(a.ID, b.ID) })
		if d, err = d.InstallConfiguration(c); err != nil {
			t.Fatal("install", err)
		}
	}
	topology, _ := d.Topology()
	target, _ := topology.Node(node)
	entry, _ := d.Entry(node)
	targetKey, _ := identity.ParseKey(entry.CurrentPeer().Key)
	observer := [32]byte(f.node.Public().(ed25519.PublicKey))
	cfg := topology.Configuration()
	probe := lifecycle.RemovalProbe{Schema: 1, Cluster: d.Cluster, Node: node, Operation: "force-" + node, Target: targetKey, Observer: observer, Epoch: topology.Epoch(), Expected: target.Revision, ConfigurationIndex: cfg.Index, RootRevision: 7, StartedAt: 10, FinishedAt: 13, Challenge: [32]byte{1}}
	probe.Signature = ed25519.Sign(f.node, lifecycle.RemovalProbeBytes(probe))
	raw, err := ChangeBytes("force-remove-node", "admin", target.Revision, NodeForceChange{ID: node, Operation: "force-" + node, Epoch: topology.Epoch(), Probe: probe})
	if err != nil {
		t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: "force-" + node, RootRevision: f.s.Object(MembersKey).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	origin, _ := json.Marshal(op)
	if d, err = d.BeginForceRemoval(node, "force-"+node, target.Revision, topology.Epoch(), origin, probe); err != nil {
		t.Fatal("begin", err)
	}
	if d, err = d.DispatchRemoval("force-"+node, d.Revision, cfg.Index, observer); err != nil {
		t.Fatal("dispatch", err)
	}
	cfg.Index++
	cfg.Members = slices.DeleteFunc(slices.Clone(cfg.Members), func(m lifecycle.Member) bool { return m.ID == node })
	if d, err = d.InstallConfiguration(cfg); err != nil {
		t.Fatal("removed configuration", err)
	}
	if phase, gone := d.GonePhase(node); !gone || phase != lifecycle.Retired {
		t.Fatal("not retired", phase)
	}
	writes, code := f.p.memberCheckpoint(f.s, d)
	if code != state.Applied {
		t.Fatal(code)
	}
	var result state.Result
	if f.s, result, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "retire-" + node, Key: MembersKey, Expected: f.s.Object(MembersKey).Revision, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied }); err != nil || result.Code != state.Applied {
		t.Fatal(result, err)
	}
}

// lab jay1 (2026-12-01): a force-removed server keeps its system network
// member, and every other member keeps it as a TUN peer. node cleanup lets
// that member and its sources go as abandoned (never closed), the staying
// member's TUN source loses the peer, and a second cleanup finds nothing.
func TestNodeCleanupAbandonsTheRemovedServersNetworkMember(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	networks := func() tenancy.Networks {
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return r.Networks
	}
	systemReport(t, f, f.node, "node-a", "use", true, networks().Revision(), nil, state.Applied)
	systemReport(t, f, b, "node-b", "join", false, networks().Revision(), nil, state.Applied)
	if len(networks().SystemMembers()) != 2 {
		t.Fatal("members", networks().SystemMembers())
	}
	// A server that is still a member is not cleaned up.
	if _, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"}); err == nil {
		t.Fatal("planned a cleanup of a current member")
	}
	retireForTest(t, f, "node-b")

	plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
	if err != nil || !plan.Valid() || plan.Done || plan.Phase != lifecycle.Retired {
		t.Fatal("plan", plan, err)
	}
	if !slices.ContainsFunc(plan.Items, func(it NodeCleanupItem) bool {
		return it.Kind == "network-member" && it.Target == tenancy.SystemNetwork && it.State == CleanupAbandon
	}) {
		t.Fatalf("items %+v", plan.Items)
	}
	bKey := [32]byte(b.Public().(ed25519.PublicKey))
	if plan.Key != bKey {
		t.Fatal("key")
	}
	// The plan signs the book revision; another key is refused.
	f.apply("cleanup-wrong", NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: [32]byte{9}}, state.ConditionFailed)
	f.apply("cleanup-b", NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key}, state.Applied)

	members := networks().SystemMembers()
	if len(members) != 1 || members[0].Node != "node-a" {
		t.Fatalf("members after cleanup: %+v", members)
	}
	for _, kind := range []string{"bridge", "tun"} {
		if f.s.Object(systemSource(kind, "node-b")).Present {
			t.Fatal("abandoned source still present", kind)
		}
		if !f.s.Object(systemSource(kind, "node-a")).Present {
			t.Fatal("staying member lost its source", kind)
		}
	}
	tun := f.s.Object(systemSource("tun", "node-a")).Value
	if strings.Contains(tun, "node-b") {
		t.Fatal("staying member still has the removed peer", tun)
	}
	if _, err := f.p.ProjectResources(f.s); err != nil {
		t.Fatal("sources after cleanup", err)
	}
	book, err := f.p.NodeCleanups(f.s)
	if err != nil || len(book.Records) != 1 || book.Records[0].Node != "node-b" {
		t.Fatal("book", book, err)
	}
	source := f.s.Object(systemSource("tun", "node-b"))
	if r, at, ok := f.p.abandonedBy(f.s, systemSource("tun", "node-b"), source.Generation); !ok || r.Key != bKey || at != 1 {
		t.Fatal("abandonedBy", r, ok)
	}
	// Again: nothing new to let go.
	plan, err = f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
	if err != nil || !plan.Done || plan.Expected != book.Revision {
		t.Fatal("second plan", plan, err)
	}
	f.apply("cleanup-b-again", NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key}, state.NotMet)
}

// lab jay3 (2026-12-01): the last member of a network (the logical network
// has no other member) lets go like any other; there is no TUN route set to
// refresh, and the plan must not fail with "tenant network policy".
func TestNodeCleanupLetsGoTheLastMemberOfANetwork(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	networks := func() tenancy.Networks {
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return r.Networks
	}
	systemReport(t, f, b, "node-b", "use", true, networks().Revision(), nil, state.Applied)
	if len(networks().SystemMembers()) != 1 {
		t.Fatal("members", networks().SystemMembers())
	}
	retireForTest(t, f, "node-b")
	plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
	if err != nil || !plan.Valid() {
		t.Fatal("plan", plan, err)
	}
	f.apply("cleanup-b", NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key}, state.Applied)
	if len(networks().SystemMembers()) != 0 {
		t.Fatal("the last member stayed", networks().SystemMembers())
	}
}
