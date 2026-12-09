// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/network"
)

type idlePacketIO struct{ stop chan struct{} }

func (m idlePacketIO) Read([]byte) (int, error)         { <-m.stop; return 0, context.Canceled }
func (m idlePacketIO) Write(b []byte) (int, error)      { return len(b), nil }
func (m idlePacketIO) SetReadDeadline(time.Time) error  { return nil }
func (m idlePacketIO) SetWriteDeadline(time.Time) error { return nil }

// One peer's path opening (a server that restarted) swaps only that peer in
// the serving plane: the plane and the other peers stay (lab 2026-12-03,
// the web went down when jay1 came back).
func TestOnePeersPathRetargetsTheServingPlane(t *testing.T) {
	spec := network.TunnelSpec{Schema: 1, Owner: "owner", Network: "system/network/sfc-system", MTU: 1280, RouteMetric: 100,
		Addresses: []netip.Prefix{netip.MustParsePrefix("10.254.0.1/32")}, Routes: []netip.Prefix{netip.MustParsePrefix("10.254.0.0/16")}}
	io := idlePacketIO{stop: make(chan struct{})}
	staying, returning := [32]byte{1}, [32]byte{2}
	plan := network.PacketPlan{Peers: map[[32]byte]network.PacketPeer{staying: {WireKey: [32]byte{11}}}}
	plane, err := network.NewPacketPlane(t.Context(), [32]byte{9}, [16]byte{8}, spec, io, network.PacketLimits{QueuePackets: 2, QueueBytes: 4096}, plan)
	if err != nil {
		t.Fatal(err)
	}
	// The reader waits in Read until io.stop closes: close it before Stop
	// waits for the reader.
	defer func() {
		close(io.stop)
		plane.Stop()
	}()
	i := &tunnelInstance{plane: plane, plan: plan, source: [32]byte{7}}
	if !i.retargetPeer(spec, returning, network.PacketPeer{WireKey: [32]byte{12}}) {
		t.Fatal("a peer's path stopped the serving plane")
	}
	if i.plane != plane || plane.Err() != nil || i.plan.Peers[staying].WireKey != ([32]byte{11}) || i.plan.Peers[returning].WireKey != ([32]byte{12}) || i.source != ([32]byte{}) {
		t.Fatalf("plan = %+v", i.plan)
	}
	if _, changed := plan.Peers[returning]; changed {
		t.Fatal("the old plan was changed in place")
	}
}

// Readiness for one server's backend does not wait for another server's
// path: with no plane it is pending, and an unknown server is pending.
func TestReadyToIsPendingWithoutAPlane(t *testing.T) {
	i := &tunnelInstance{}
	if err := i.ReadyTo("k", "jay2"); !errors.Is(err, errTunnelPending) {
		t.Fatal(err)
	}
	if err := i.Serving("k"); !errors.Is(err, errTunnelPending) {
		t.Fatal(err)
	}
}
