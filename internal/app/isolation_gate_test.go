// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/workload"
)

// A start waits until the applied isolation holds the Bridge it attaches to,
// and one tenant's missing Bridge holds no other's start.
func TestContainerStartWaitsForItsIsolation(t *testing.T) {
	spec := func(bridge string, generation uint64) string {
		raw, err := json.Marshal(workload.ContainerSpec{Schema: 1, Node: "owner", Image: "sha256:" + strings.Repeat("a", 64), Command: []string{"/job"}, Bridge: bridge, BridgeGeneration: generation, IPv4: netip.MustParseAddr("192.0.2.2"), Memory: 32 << 20, NanoCPU: 1e8})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	var g isolationGate
	one, two := spec("network/bridge/one/app/lan/node", 3), spec("network/bridge/two/app/lan/node", 7)
	for range 2 {
		if err := g.check("one", one); !errors.Is(err, reconcile.ErrPending) {
			t.Fatal("started before the isolation was applied", err)
		}
	}
	at := func(owner string, generation uint64) isolatedBridge {
		return isolatedBridge{"network/bridge/" + owner + "/app/lan/node", generation}
	}
	if n := g.open([]isolatedBridge{at("one", 3)}); n != 1 {
		t.Fatal("waiting starts", n)
	}
	if err := g.check("one", one); err != nil {
		t.Fatal(err)
	}
	if err := g.check("two", two); !errors.Is(err, reconcile.ErrPending) {
		t.Fatal("started on a Bridge no table holds", err)
	}
	g.open([]isolatedBridge{at("two", 6)})
	if err := g.check("two", two); !errors.Is(err, reconcile.ErrPending) {
		t.Fatal("started on a later Bridge than the table holds", err)
	}
	g.open([]isolatedBridge{at("two", 7)})
	if err := g.check("two", two); err != nil {
		t.Fatal(err)
	}
}

// A Bridge being replaced has two generations in the table: both start.
// Only what the applied table holds counts, not what was merely built.
func TestIsolationKeepsEveryAppliedBridge(t *testing.T) {
	built := map[string]isolatedBridge{"old": {"network/bridge/a", 3}, "new": {"network/bridge/a", 4}, "wanted": {"network/bridge/a", 5}}
	applied := &network.IsolationSpec{Bridges: []network.IsolationBridge{{Device: "old"}, {Device: "new"}}}
	var g isolationGate
	g.open(appliedBridges(applied, built))
	for generation, want := range map[uint64]bool{3: true, 4: true, 5: false} {
		if g.covered[isolatedBridge{"network/bridge/a", generation}] != want {
			t.Fatal("generation", generation, "covered", !want)
		}
	}
}

// The table of an earlier node key's owner opens the server's one gate.
func TestIsolationGateIsSharedByNodeKeyOwners(t *testing.T) {
	root := &Runtime{}
	earlier := &Runtime{parentRuntime: root}
	if earlier.gate() != root.gate() {
		t.Fatal("an earlier key's owner has its own gate")
	}
}
