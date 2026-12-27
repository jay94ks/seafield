// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/config"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// clusterNodeNames are the member names of newClusterNodes: node-a (the
// fixture's own node), node-b, node-c, ...
func clusterNodeNames(count int) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = "node-" + string(rune('a'+i))
	}
	return out
}

// newClusterNodes is the control fixture with count full members (node-a ...),
// each joined with its own key, all allowed for the tenant "tenant" and given
// the same node quota (global and tenant), so a plan spanning several nodes
// runs end to end through the FSM (the hsim-compute shape). keys maps a node
// name to its key; node-a's is f.node.
func newClusterNodes(t *testing.T, count int) (*backupCoreFixture, map[string]ed25519.PrivateKey) {
	t.Helper()
	if count < 1 || count > 20 {
		t.Fatal("a cluster of", count, "nodes")
	}
	f := newBackupCore(t)
	names := clusterNodeNames(count)
	keys := map[string]ed25519.PrivateKey{names[0]: f.node}
	for i, name := range names[1:] {
		keys[name] = joinTestNode(t, f, name, byte(130+i), fmt.Sprintf("127.0.0.1:%d", 8002+i), uint64(12+4*i))
	}
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.Deploy, access.ManageNetwork, access.ManageServices)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := c.Tenant("tenant")
	if count > 1 {
		f.apply("nodes-all", "set-nodes", tenant.Revision, NodeChangeTo("tenant", tenant.AllowedNodes, names), state.Applied)
	}
	for _, scope := range []string{"", "tenant"} {
		for _, node := range names {
			f.apply("nodes-limit-"+scope+node, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: node, Capacity: workload.Resources{CPU: 24e9, Memory: 64 << 30}, Networks: 4, MaxConsumers: 64, PacketQueuePackets: 4, PacketQueueBytes: 8192, MaxIngressInstances: 16, MaxIngressListeners: 64, MaxIngressRequests: 2048, MaxIngressConnections: 16384, IngressBufferBytes: 128 << 20}, state.Applied)
		}
	}
	return f, keys
}

// The N-node fixture: every member is a full member with its own key, the
// tenant may use all of them and each has its quota.
func TestClusterNodesFixtureJoinsEveryMember(t *testing.T) {
	f, keys := newClusterNodes(t, 5)
	if len(keys) != 5 {
		t.Fatal("keys", len(keys))
	}
	members, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("tenant")
	resources, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	for name, key := range keys {
		if !members.MemberKey([32]byte(key.Public().(ed25519.PublicKey))) {
			t.Errorf("%s is not a member", name)
		}
		if !containsString(tenant.AllowedNodes, name) {
			t.Errorf("%s is not a tenant node: %v", name, tenant.AllowedNodes)
		}
		if _, ok := resources.Quotas.Limit("tenant", name); !ok {
			t.Errorf("%s has no tenant quota", name)
		}
	}
}

func containsString(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

// tunNetwork creates the tenant's external TUN network name with every named
// node as a member (pool 10.80.<i>.0/24 each), like the lab's hsim-net.
func tunNetwork(t *testing.T, f *backupCoreFixture, name string, nodes []string) {
	t.Helper()
	network := tenancy.TUNDefinition{Tenant: "tenant", Name: name}
	for i, node := range nodes {
		network.Members = append(network.Members, tenancy.TUNNode{Node: node, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.80.%d.0/24", i+1)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.80.%d.1", i+1)), MTU: 1280}}})
	}
	managedDNSChange(t, f, "net-"+name, "create-tun-network", 0, network, state.Applied)
}

func joinTestNode(t *testing.T, f *backupCoreFixture, name string, seed byte, endpoint string, idx uint64) ed25519.PrivateKey {
	t.Helper()
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, 32))
	bkey := [32]byte(b.Public().(ed25519.PublicKey))
	akey := [32]byte(f.node.Public().(ed25519.PublicKey))
	d, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	peer := config.Peer{ID: name, Name: nodeid.Name(name), Key: hex.EncodeToString(bkey[:]), Endpoint: endpoint}
	d, err = d.Invite(peer, "mock-join-"+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := d.Entry(name)
	d, err = d.Dispatch(name, entry.Revision, entry.Job.Pending.ID, idx-2, akey)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ = d.Entry(name)
	d, err = d.Observe(name, entry.Revision, entry.Job.Pending.ID, idx, peer)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ = d.Entry(name)
	ack := membership.Ack{Schema: 1, Cluster: f.p.Cluster, Node: name, JoinID: entry.JoinID, Key: bkey, ConfigurationIndex: idx, AppliedIndex: idx + 1}
	ack.Signature = ed25519.Sign(b, membership.AckBytes(ack))
	d, err = d.Installed(ack, entry.Revision)
	if err != nil {
		t.Fatal(err)
	}
	writes, code := f.p.memberCheckpoint(f.s, d)
	if code != state.Applied {
		t.Fatal(code)
	}
	f.s, _, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: 1, RequestID: "mock-members-" + name, Key: MembersKey, Expected: f.s.Object(MembersKey).Revision, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil {
		t.Fatal(err)
	}
	return b
}
