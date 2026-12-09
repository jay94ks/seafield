// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network"
)

// x8app 2026-12-08 (vps1 ingress, jay2/jay4 backends over a TUN network): a
// redeploy commits each task's successor while the original keeps serving.
// The packet policy named only the successor's address, so the original
// went unreachable over the TUN (upstream-dial-timeout, then 503) until the
// successor was ready. The original stays a network endpoint while the
// book holds its address; the two packets' targets are their own.
func TestSurgedOriginalStaysAPacketEndpoint(t *testing.T) {
	const task = "workload/task/vt/x8app/w2/n2/0"
	var node [32]byte
	node[0] = 7
	owner := hex.EncodeToString(node[:])
	b, _ := network.NewBook(8)
	b, err := b.AddPool(network.Pool{ID: "p", Network: "n2", Owner: owner, Prefix: netip.MustParsePrefix("198.19.100.0/28"), Gateway: netip.MustParseAddr("198.19.100.1"), MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	b, original, err := b.Reserve(task, owner, "n2", "", 5480, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, held := surgedOriginal(b, task, 5480, original.Address); held {
		t.Fatal("a task without a successor got a second endpoint")
	}
	b, successor, err := b.Reserve(task, owner, "n2", "", 5500, netip.Addr{})
	if err != nil {
		t.Fatal(err)
	}
	older, packetOwner, held := surgedOriginal(b, task, 5500, successor.Address)
	if !held || older != original || packetOwner != node {
		t.Fatal("the surged original is no endpoint", older, held)
	}
	cluster := [32]byte{1}
	id := network.NetworkID(cluster, "vt/n2")
	if _, err := network.NewPacketPolicy([]network.Endpoint{
		{Owner: node, Network: id, ID: network.EndpointID(cluster, "vt/n2", "o", "k", successor.Generation, successor.Address), Address: successor.Address},
		{Owner: node, Network: id, ID: network.EndpointID(cluster, "vt/n2", "o", "k", older.Generation, older.Address), Address: older.Address},
	}); err != nil {
		t.Fatal("the original and its successor together", err)
	}
	// Once retired (released), only the successor is left.
	if b, err = b.Release(original); err != nil {
		t.Fatal(err)
	}
	if _, _, held := surgedOriginal(b, task, 5500, successor.Address); held {
		t.Fatal("a released original stayed an endpoint")
	}
}

// x8app 2026-12-08 on #1703: the book had no original (its app published no
// DNS group), so the original left the packet policy the moment its
// successor was committed. The app's inventory still names the original
// that runs; its address stays an endpoint while it is in the successor's
// pool and no other endpoint holds it.
func TestRunningOriginalStaysAPacketEndpoint(t *testing.T) {
	cluster := [32]byte{1}
	var node [32]byte
	node[0] = 7
	owner := hex.EncodeToString(node[:])
	task := deployment.ResourceKey("task", "vt", "x8app", "w2")
	endpoint := task + "/n2/0"
	b, _ := network.NewBook(8)
	b, err := b.AddPool(network.Pool{ID: "p", Network: "vt/n2", Owner: owner, Prefix: netip.MustParsePrefix("198.19.100.0/28"), Gateway: netip.MustParseAddr("198.19.100.1"), MTU: 1400})
	if err != nil {
		t.Fatal(err)
	}
	b, successor, err := b.Reserve(endpoint, owner, "vt/n2", "", 5500, netip.MustParseAddr("198.19.100.3"))
	if err != nil {
		t.Fatal(err)
	}
	goal := func(address string) state.Object {
		config, _ := json.Marshal(deployment.ComposeService{Networks: map[string]deployment.Attachment{"n2": {IPv4: address}}})
		raw, _ := json.Marshal(deployment.GoalCommand{Schema: 1, Cluster: cluster, Tenant: "vt", App: "x8app", Deployment: "x8app", Kind: "task", Node: "jay2", Owner: node, Config: config})
		return state.Object{Present: true, Value: string(raw), Generation: 5480, Revision: 5480}
	}
	p := control.ResourceProjection{Addresses: b, RunningOriginals: map[string]state.Object{task: goal("198.19.100.2")}}
	a, generation, running := runningOriginalAddress(cluster, p, task, "n2", 0, endpoint, successor, successor.Address)
	if !running || a != netip.MustParseAddr("198.19.100.2") || generation != 5480 {
		t.Fatal("the running original is no endpoint", a, generation, running)
	}
	if _, _, running := runningOriginalAddress(cluster, p, task, "n2", 1, endpoint, successor, successor.Address); running {
		t.Fatal("an original without that family got an endpoint")
	}
	for name, address := range map[string]string{"same address": "198.19.100.3", "another pool": "198.19.101.2"} {
		p.RunningOriginals[task] = goal(address)
		if _, _, running := runningOriginalAddress(cluster, p, task, "n2", 0, endpoint, successor, successor.Address); running {
			t.Fatal(name)
		}
	}
	// An address another endpoint holds now is never the original's.
	b, _, err = b.Reserve("other/n2/0", owner, "vt/n2", "", 9, netip.MustParseAddr("198.19.100.2"))
	if err != nil {
		t.Fatal(err)
	}
	p = control.ResourceProjection{Addresses: b, RunningOriginals: map[string]state.Object{task: goal("198.19.100.2")}}
	if _, _, running := runningOriginalAddress(cluster, p, task, "n2", 0, endpoint, successor, successor.Address); running {
		t.Fatal("a reused address stayed the original's")
	}
	delete(p.RunningOriginals, task)
	if _, _, running := runningOriginalAddress(cluster, p, task, "n2", 0, endpoint, successor, successor.Address); running {
		t.Fatal("a gone original stayed an endpoint")
	}
}
