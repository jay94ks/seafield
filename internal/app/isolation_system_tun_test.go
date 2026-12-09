// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
)

type recordedSystem struct{ calls int }

func (s *recordedSystem) ReconcileSystem(cluster.View) error { s.calls++; return nil }

// Lab 2026-12-07 (jay4): the tenants' isolation failed and the pass
// returned before any TUN, sfc-system's too. A failed isolation still
// reconciles sfc-system's TUN, and still reports the failure.
func TestFailedIsolationStillReconcilesSystemTUN(t *testing.T) {
	failure := errors.Join(network.ErrPolicy, errors.New("isolation"))
	system := &recordedSystem{}
	if err := failedIsolation(failure, cluster.View{}, system); !errors.Is(err, network.ErrPolicy) || system.calls != 1 {
		t.Fatalf("failed isolation: err %v, sfc-system reconciled %d times", err, system.calls)
	}
	if err := failedIsolation(failure, cluster.View{}, nil); !errors.Is(err, network.ErrPolicy) {
		t.Fatalf("no TUN runtime: %v", err)
	}

	// ReconcileSystem takes sfc-system's view alone, with its committed TUN
	// spec, and no tenant network's.
	owner := "owner-a"
	systemName := tenancy.PacketNamespace("", tenancy.SystemNetwork)
	systemSpec := network.TunnelSpec{Owner: owner, Network: systemName, MTU: 1280, Addresses: []netip.Prefix{netip.MustParsePrefix("10.254.240.4/32")}}
	tenantName := tenancy.PacketNamespace("b5a", "n2")
	views := map[string]tunnelView{
		systemName: {Topology: network.TunnelTopology{Tunnels: map[string]network.TunnelSpec{"sys": systemSpec}}},
		tenantName: {Topology: network.TunnelTopology{Tunnels: map[string]network.TunnelSpec{"n2": {Owner: owner, Network: tenantName}}}},
	}
	var got []string
	var spec network.TunnelSpec
	err := reconcileSystemView(views, owner, func(name string, view tunnelView) error {
		got = append(got, name)
		_, spec, _ = tunnelFor(view.Topology.Tunnels, owner)
		return nil
	})
	if err != nil || len(got) != 1 || got[0] != systemName || spec.Network != systemName || spec.MTU != 1280 {
		t.Fatalf("reconciled %v with %+v, err %v", got, spec, err)
	}
	// a server with no sfc-system TUN reconciles nothing
	got = nil
	if err := reconcileSystemView(views, "owner-b", func(name string, _ tunnelView) error { got = append(got, name); return nil }); err != nil || len(got) != 0 {
		t.Fatalf("other owner: %v %v", got, err)
	}
	// its failure is reported as sfc-system's
	if err := reconcileSystemView(views, owner, func(string, tunnelView) error { return network.ErrPolicy }); !errors.Is(err, network.ErrPolicy) {
		t.Fatalf("sfc-system failure: %v", err)
	}
}
