// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// An app's accepted reference holds only its own server's share of a TUN
// network. Another server joining or leaving rewrites the other members'
// route sets in place; the app keeps running (virtual-bridge B5: adding
// jay4 to b5b/n4 under b4 was refused "invalid", tech lead A 2026-12-07).
// Draining the app's own member is refused with its reason.
func TestJoinAndLeaveKeepAnAppReferenceOnAnotherServer(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	managedDNSTaskCoreBegin(t, f, "first", "10.80.1.10", "shared")
	managedDNSTaskCoreSubmit(t, f, "first", deployment.ResourceKey("network-ref", "tenant", "first", "lan/node-a"), true, state.Applied)
	const x = "8e6b69b6b33a1cf8" // a server id that starts with a digit, as in the lab
	joinTestNodeX(t, f, x)
	c, _ := f.p.Catalog(f.s)
	tenant, _ := c.Tenant("tenant")
	f.apply("x-nodes", "set-nodes", tenant.Revision, NodeChangeTo("tenant", tenant.AllowedNodes, append(slices.Clone(tenant.AllowedNodes), x)), state.Applied)
	for _, scope := range []string{"", "tenant"} {
		f.apply("x-quota-"+scope, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: x, Capacity: workload.Resources{CPU: 8, Memory: 80}, Networks: 8, MaxConsumers: 8, PacketQueuePackets: 4, PacketQueueBytes: 8192}, state.Applied)
	}
	r, _ := f.p.Resources(f.s)
	join := NetworkJoin{Tenant: "tenant", Name: "services", Member: tenancy.TUNNode{Node: x, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.80.3.0/24"), Gateway: netip.MustParseAddr("10.80.3.1"), MTU: 1280}}}}
	managedDNSChange(t, f, "join-x", "join-tun-network", r.Networks.Revision(), join, state.Applied)
	if _, err := f.p.ProjectResources(f.s); err != nil {
		t.Fatal("the app's reference broke when another server joined", err)
	}

	// node-b leaves: drain, then its signed closure.
	r, _ = f.p.Resources(f.s)
	leaving, _ := r.Networks.NamedNetwork("tenant", "services", "node-b")
	managedDNSChange(t, f, "drain-b", "drain-network", leaving.Revision, NetworkSelection{Tenant: "tenant", ID: leaving.ID}, state.Applied)
	r, _ = f.p.Resources(f.s)
	drained, _ := r.Networks.Network("tenant", leaving.ID)
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{125}, 32)) // joinTestNodeB
	closure := tenancy.NetworkClosure{Cluster: f.p.Cluster, Tenant: "tenant", Network: leaving.ID, Node: "node-b", Owner: leaving.Owner, Generation: leaving.Generation, Revision: drained.Revision, NativeGone: true}
	closure.Signature = ed25519.Sign(b, tenancy.NetworkClosureBytes(closure))
	managedDNSChange(t, f, "leave-b", "leave-tun-network", drained.Revision, closure, state.Applied)
	if _, err := f.p.ProjectResources(f.s); err != nil {
		t.Fatal("the app's reference broke when another server left", err)
	}

	// The app's own member cannot be drained under it.
	r, _ = f.p.Resources(f.s)
	own, _ := r.Networks.NamedNetwork("tenant", "services", "node-a")
	_, res := managedDNSChange(t, f, "drain-a", "drain-network", own.Revision, NetworkSelection{Tenant: "tenant", ID: own.ID}, state.NotMet)
	if !strings.HasPrefix(res.Reason, "NETWORK_IN_USE: app first uses network services on server node-a") {
		t.Fatal("reason", res.Reason)
	}
}

func joinTestNodeX(t *testing.T, f *backupCoreFixture, id string) ed25519.PrivateKey {
	t.Helper()
	b := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{77}, 32))
	bkey := [32]byte(b.Public().(ed25519.PublicKey))
	akey := [32]byte(f.node.Public().(ed25519.PublicKey))
	d, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	peer := config.Peer{ID: id, Name: "jay4", Key: hex.EncodeToString(bkey[:]), Endpoint: "127.0.0.1:8003"}
	d, err = d.Invite(peer, "mock-join-x", nil)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := d.Entry(id)
	d, err = d.Dispatch(id, entry.Revision, entry.Job.Pending.ID, 10, akey)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ = d.Entry(id)
	d, err = d.Observe(id, entry.Revision, entry.Job.Pending.ID, 12, peer)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ = d.Entry(id)
	ack := membership.Ack{Schema: 1, Cluster: f.p.Cluster, Node: id, JoinID: entry.JoinID, Key: bkey, ConfigurationIndex: 12, AppliedIndex: 13}
	ack.Signature = ed25519.Sign(b, membership.AckBytes(ack))
	d, err = d.Installed(ack, entry.Revision)
	if err != nil {
		t.Fatal(err)
	}
	writes, code := f.p.memberCheckpoint(f.s, d)
	if code != state.Applied {
		t.Fatal(code)
	}
	var res state.Result
	f.s, res, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), Expected: f.s.Object(MembersKey).Revision, RequestID: "mock-members-x", Key: MembersKey, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || res.Code != state.Applied {
		t.Log(res)
		t.Fatal(err)
	}
	return b
}
