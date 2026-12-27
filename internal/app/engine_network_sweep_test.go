// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/tests/enginefake"

	"github.com/moby/moby/client"
)

// lab jay3 (2026-12-01): a server that was removed and added again with a new
// key finds the empty bridge network its earlier key made in the Engine; its
// pool blocks the same pool of the new key's Bridge. The sweep removes it,
// and keeps what a key of this server made.
func TestSweepRemovesTheEmptyEngineNetworksOfAnEarlierIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "sw")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	fake, err := enginefake.Start(root)
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	dc, err := engine.Open(ctx, fake.Endpoint(), "node-a")
	if err != nil {
		t.Fatal(err)
	}
	defer dc.API.Close()
	manager, err := network.OpenManager(filepath.Join(root, "bridges.db"), dc)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	r := &Runtime{ctx: ctx, docker: dc, owner: "cluster/current", network: manager}
	for name, owner := range map[string]string{"stale": "cluster/earlier", "mine": "cluster/current"} {
		if _, err := dc.API.NetworkCreate(ctx, name, client.NetworkCreateOptions{Labels: map[string]string{"org.sfc.kind": "bridge", "org.sfc.owner": owner}}); err != nil {
			t.Fatal(err)
		}
	}
	// A network of someone else's kind is never touched.
	if _, err := dc.API.NetworkCreate(ctx, "other", client.NetworkCreateOptions{Labels: map[string]string{"org.sfc.owner": "cluster/earlier"}}); err != nil {
		t.Fatal(err)
	}
	r.sweepStaleEngineNetworks()
	names := map[string]bool{}
	listed, err := dc.API.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range listed.Items {
		names[n.Name] = true
	}
	// "mine" has this server's owner and no record, so it goes too.
	if names["stale"] || names["mine"] || !names["other"] {
		t.Fatalf("networks after the sweep: %v", names)
	}
}

// lab jay4 (2026-12-07): an empty bridge network of this server's own owner
// that no record of its journal names (a lost record) took the pool of the
// current Bridge when the Engine restarted. The sweep removes it and keeps
// the networks the journal names.
func TestSweepRemovesTheEmptyEngineNetworksNoRecordNames(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "sw")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	fake, err := enginefake.Start(root)
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()
	dc, err := engine.Open(ctx, fake.Endpoint(), "cluster/current")
	if err != nil {
		t.Fatal(err)
	}
	defer dc.API.Close()
	manager, err := network.OpenManager(filepath.Join(root, "bridges.db"), dc)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	p := netip.MustParsePrefix("198.19.51.0/28")
	spec := network.BridgeSpec{Schema: 1, Network: "net", Owner: dc.Owner, MTU: 1400, Pools: []network.Pool{{ID: "main", Network: "net", Owner: dc.Owner, Prefix: p, Gateway: p.Addr().Next(), MTU: 1400}}}
	if err := manager.Desired("bridge/current", 1, 2, &spec, 4); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(spec)
	current, err := dc.Identity("bridge", "bridge/current", reconcile.Resource{Generation: 2, Spec: string(raw), Present: true})
	if err != nil {
		t.Fatal(err)
	}
	lost, err := dc.Identity("bridge", "bridge/earlier", reconcile.Resource{Generation: 1, Spec: string(raw), Present: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []engine.Identity{current, lost} {
		if _, err := dc.API.NetworkCreate(ctx, id.Name, client.NetworkCreateOptions{Labels: id.Labels}); err != nil {
			t.Fatal(err)
		}
	}
	// An empty network taken over from the old cluster carries its owner and
	// stays after the cutover is closed, as long as it is on record.
	taken := map[string]string{"org.sfc.owner": "cluster/old", "org.sfc.kind": "bridge", "org.sfc.key": "bridge/taken"}
	for _, name := range []string{"sfc-bridge-takenover", "sfc-bridge-leftover"} {
		if _, err := dc.API.NetworkCreate(ctx, name, client.NetworkCreateOptions{Labels: taken}); err != nil {
			t.Fatal(err)
		}
	}
	record := filepath.Join(root, "old-networks.json")
	if err := os.WriteFile(record, []byte(`{"bridge/current-taken":{"Name":"sfc-bridge-takenover","Key":"bridge/taken","Owner":"cluster/old"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := network.OpenOldNetworks(record, nil, func() bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	manager.UseOldNetworks(old)
	r := &Runtime{ctx: ctx, docker: dc, owner: dc.Owner, network: manager}
	r.sweepStaleEngineNetworks()
	names := map[string]bool{}
	listed, err := dc.API.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range listed.Items {
		names[n.Name] = true
	}
	if !names["sfc-bridge-takenover"] || names["sfc-bridge-leftover"] {
		t.Fatalf("taken-over network after the sweep: %v", names)
	}
	if names[lost.Name] || !names[current.Name] {
		t.Fatalf("networks after the sweep: %v", names)
	}
	// A record whose target cannot be named stops the judging: nothing of
	// this server's owner is removed then.
	if _, err := dc.API.NetworkCreate(ctx, lost.Name, client.NetworkCreateOptions{Labels: lost.Labels}); err != nil {
		t.Fatal(err)
	}
	other := spec
	other.Owner = "cluster/other"
	other.Pools = []network.Pool{spec.Pools[0]}
	other.Pools[0].Owner = other.Owner
	other.Pools[0].Prefix = netip.MustParsePrefix("198.19.52.0/28")
	other.Pools[0].Gateway = netip.MustParseAddr("198.19.52.1")
	if err := manager.Desired("bridge/unnamed", 1, 1, &other, 4); err != nil {
		t.Fatal(err)
	}
	foreign := map[string]string{"org.sfc.owner": "cluster/old", "org.sfc.kind": "bridge", "org.sfc.key": "bridge/x"}
	if _, err := dc.API.NetworkCreate(ctx, "sfc-bridge-foreign", client.NetworkCreateOptions{Labels: foreign}); err != nil {
		t.Fatal(err)
	}
	r.sweepStaleEngineNetworks()
	for _, name := range []string{lost.Name, "sfc-bridge-foreign"} {
		if _, err := dc.API.NetworkInspect(ctx, name, client.NetworkInspectOptions{}); err != nil {
			t.Fatal("removed while a record could not be named:", err)
		}
	}
}
