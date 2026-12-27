// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// A TUN with no open virtual bridge keeps exactly its committed bytes; an
// open one adds the other network's pools to its own host table, looked up
// from its pools, as local layout only: the same device identity, the same
// committed layout, and the serving plane retargets onto it and back
// without a new plane.
func TestBridgeRoutesAreLocalLayoutOnTheSameTUN(t *testing.T) {
	spec := TunnelSpec{Schema: 1, Owner: "owner", Network: "tenant/a/network/n", MTU: 1280, RouteMetric: 100,
		Addresses: []netip.Prefix{netip.MustParsePrefix("10.9.0.1/32")}, Routes: []netip.Prefix{netip.MustParsePrefix("10.9.1.0/24")}}
	committed, _ := json.Marshal(spec)
	pools := []netip.Prefix{netip.MustParsePrefix("10.9.0.0/26")}
	for _, none := range [][]netip.Prefix{nil, {}} {
		if b, _ := json.Marshal(WithBridgeRoutes(spec, none, pools)); string(b) != string(committed) {
			t.Fatalf("no bridge changed the spec bytes: %s", b)
		}
	}
	if b, _ := json.Marshal(WithBridgeRoutes(spec, []netip.Prefix{netip.MustParsePrefix("10.8.1.0/24")}, nil)); string(b) != string(committed) {
		t.Fatalf("a bridge with no local pool to route from changed the spec: %s", b)
	}
	other := []netip.Prefix{netip.MustParsePrefix("10.8.2.0/24"), netip.MustParsePrefix("10.8.1.0/24"),
		netip.MustParsePrefix("10.9.1.0/25"), netip.MustParsePrefix("10.9.0.1/32")} // the last two overlap this TUN
	bridged := WithBridgeRoutes(spec, other, pools)
	want := []netip.Prefix{netip.MustParsePrefix("10.8.1.0/24"), netip.MustParsePrefix("10.8.2.0/24")}
	// Not the main table (lab B5 2026-12-07): the host table and its rules.
	if !slices.Equal(bridged.BridgeRoutes, want) || !slices.Equal(bridged.HostRoutes, want) || !slices.Equal(bridged.Routes, spec.Routes) || !slices.Equal(bridged.HostSources, pools) {
		t.Fatal("bridge routes", bridged.Routes, bridged.HostRoutes, bridged.BridgeRoutes, bridged.HostSources)
	}
	if !slices.Equal(bridged.Overlay(), append(slices.Clone(want), spec.Routes...)) {
		t.Fatal("overlay", bridged.Overlay())
	}
	raw, _ := json.Marshal(bridged)
	if _, err := DecodeTunnel(string(raw)); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(bridged.CommittedLayout()); string(b) != string(committed) {
		t.Fatalf("committed layout: %s", b)
	}
	if stableTunnelSpec(bridged) != stableTunnelSpec(spec) {
		t.Fatal("bridge routes changed the device identity")
	}
	stray := bridged.Clone()
	stray.BridgeRoutes = append(stray.BridgeRoutes, netip.MustParsePrefix("10.7.0.0/24"))
	if raw, _ := json.Marshal(stray); func() bool { _, err := DecodeTunnel(string(raw)); return err == nil }() {
		t.Fatal("a bridge route that HostRoutes does not hold decoded")
	}

	p, err := NewPacketPlane(t.Context(), [32]byte{91}, [16]byte{92}, spec, newRouteMemoryIO(), PacketLimits{QueuePackets: 2, QueueBytes: 4096}, PacketPlan{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if p.routed(ipv4To("10.8.1.5")) {
		t.Fatal("routed the other network before the bridge opened")
	}
	if p.Retarget(bridged, PacketPlan{}) != nil || !p.routed(ipv4To("10.8.1.5")) || !p.routed(ipv4To("10.9.1.5")) {
		t.Fatal("opening the bridge did not retarget the serving plane")
	}
	if p.Retarget(spec, PacketPlan{}) != nil || p.routed(ipv4To("10.8.1.5")) || p.Err() != nil {
		t.Fatal("closing the bridge did not retarget the serving plane")
	}
}

// A journal written by the main-table layout of #1668 (bridge routes in
// Routes) still decodes after the upgrade, gives the same committed layout
// and relayouts onto the host table (lab B5 2026-12-07: jay4's TUN journals
// failed to decode, its isolation and every TUN stopped).
func TestBridgeRoutesOldMainTableJournalDecodes(t *testing.T) {
	committed := TunnelSpec{Schema: 1, Owner: "owner", Network: "tenant/a/network/n", MTU: 1280, RouteMetric: 100,
		Addresses: []netip.Prefix{netip.MustParsePrefix("10.9.0.1/32")}, Routes: []netip.Prefix{netip.MustParsePrefix("10.9.1.0/24")}}
	old := committed.Clone()
	old.Routes = []netip.Prefix{netip.MustParsePrefix("10.8.1.0/24"), netip.MustParsePrefix("10.9.1.0/24")}
	old.BridgeRoutes = []netip.Prefix{netip.MustParsePrefix("10.8.1.0/24")}
	raw, _ := json.Marshal(old)
	decoded, err := DecodeTunnel(string(raw))
	if err != nil {
		t.Fatal("old layout journal does not decode:", err)
	}
	want, _ := json.Marshal(committed)
	if b, _ := json.Marshal(decoded.CommittedLayout()); string(b) != string(want) {
		t.Fatalf("committed layout of the old journal: %s", b)
	}
	both := old.Clone()
	both.HostRoutes, both.HostSources = []netip.Prefix{netip.MustParsePrefix("10.8.1.0/24")}, []netip.Prefix{netip.MustParsePrefix("10.9.0.0/26")}
	if raw, _ := json.Marshal(both); func() bool { _, err := DecodeTunnel(string(raw)); return err == nil }() {
		t.Fatal("a bridge route in both tables decoded")
	}
	m, err := OpenTunnelManager(filepath.Join(t.TempDir(), "tunnel.db"), "owner")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err = m.Desired("tun/a", 5, 5, &old, 2); err != nil {
		t.Fatal(err)
	}
	// The start-up sweep keeps its device: named by key and generation.
	if name, _ := TunnelDeviceName("tun/a", 5, committed); !slices.Contains(m.OwnDevices(), name) {
		t.Fatal("the old layout journal's device is not named as own", m.OwnDevices(), name)
	}
	next := WithBridgeRoutes(committed, old.BridgeRoutes, []netip.Prefix{netip.MustParsePrefix("10.9.0.0/26")})
	if changed, err := m.Relayout("tun/a", 5, 5, next); err != nil || !changed {
		t.Fatal("relayout from the old layout", changed, err)
	}
}

// An open bridge's routes reach a TUN already recorded at this revision by
// Relayout: the committed input is the same. A different committed overlay
// is still a real change Relayout refuses.
func TestTunnelManagerRelayoutTakesBridgeRoutes(t *testing.T) {
	m, err := OpenTunnelManager(filepath.Join(t.TempDir(), "tunnel.db"), "cluster/a")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	committed := hostRouteSpec()
	local := LocalHostRoutes(committed.CommittedLayout(), committed.HostSources)
	if err = m.Desired("tun/a", 74, 74, &local, 2); err != nil {
		t.Fatal(err)
	}
	bridged := WithBridgeRoutes(local, []netip.Prefix{netip.MustParsePrefix("10.8.1.0/24")}, local.HostSources)
	if !slices.Contains(bridged.HostRoutes, netip.MustParsePrefix("10.8.1.0/24")) || !slices.Equal(bridged.HostSources, local.HostSources) {
		t.Fatal("bridge routes join the server addresses' host table", bridged.HostRoutes, bridged.HostSources)
	}
	if changed, err := m.Relayout("tun/a", 74, 74, bridged); err != nil || !changed {
		t.Fatal("relayout onto the bridge routes", changed, err)
	}
	if err = m.Desired("tun/a", 74, 74, &bridged, 2); err != nil {
		t.Fatal(err)
	}
	if changed, err := m.Relayout("tun/a", 74, 74, local); err != nil || !changed {
		t.Fatal("relayout off the bridge routes", changed, err)
	}
	moved := local.Clone()
	moved.Routes = append(moved.Routes, netip.MustParsePrefix("198.19.92.0/28"))
	if changed, err := m.Relayout("tun/a", 74, 74, moved); err != nil || changed {
		t.Fatal("relayout took a committed route change", changed, err)
	}
}

// In an isolated namespace: a TUN applied with #1668's layout (an open
// bridge's route in Routes, the main table) is opened by this build after a
// restart: its device stays named as own, and the next relayout moves the
// route into the host table on the same device and prunes the main one
// (lab B5 r3 2026-12-07, jay4).
func TestRealBoundaryTunnelBridgeRoutesFromOldJournal(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("requires the documented isolated network namespace and rollback plan")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || host == current || os.Geteuid() != 0 {
		t.Fatal("refusing kernel mutation outside isolated privileged namespace", host, current, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	spec := TunnelSpec{Schema: 1, Owner: "cluster/bridge-old", Network: "tenant/t/network/n", MTU: 1280, RouteMetric: 100,
		Addresses: []netip.Prefix{netip.MustParsePrefix("198.19.80.1/32")}, Routes: []netip.Prefix{netip.MustParsePrefix("198.19.81.0/28")}}
	bridge, pools := netip.MustParsePrefix("198.19.85.0/28"), []netip.Prefix{netip.MustParsePrefix("198.19.79.0/28")}
	old := spec.Clone()
	old.Routes = []netip.Prefix{netip.MustParsePrefix("198.19.81.0/28"), bridge}
	old.BridgeRoutes = []netip.Prefix{bridge}
	path, key := filepath.Join(t.TempDir(), "tunnel.db"), "network/tun/bridge-old"
	m, err := OpenTunnelManager(path, spec.Owner)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Desired(key, 1, 1, &old, 2); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(ctx, key); err != nil {
		t.Fatal("old layout apply", err)
	}
	name, _ := TunnelDeviceName(key, 1, spec)
	link, err := netlink.LinkByName(name)
	if err != nil {
		t.Fatal(err)
	}
	routes := func(table int) int {
		t.Helper()
		rows, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{LinkIndex: link.Attrs().Index, Dst: prefixNet(bridge), Table: table}, netlink.RT_FILTER_OIF|netlink.RT_FILTER_DST|netlink.RT_FILTER_TABLE)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	if routes(unix.RT_TABLE_MAIN) != 1 {
		t.Fatal("the old layout did not route the bridge in the main table")
	}
	if err = m.Close(); err != nil { // sfcd restarts on the new build
		t.Fatal(err)
	}
	if m, err = OpenTunnelManager(path, spec.Owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if !slices.Contains(m.OwnDevices(), name) {
		t.Fatal("the old layout TUN is not this journal's device", m.OwnDevices())
	}
	own := func() map[string]bool {
		out := map[string]bool{}
		for _, n := range m.OwnDevices() {
			out[n] = true
		}
		return out
	}
	if removed, _, err := RemoveIdleForeignDevices(own, false, nil); err != nil || slices.Contains(removed, name) {
		t.Fatal("swept the old layout TUN", removed, err)
	}
	next := WithBridgeRoutes(spec, []netip.Prefix{bridge}, pools)
	if changed, err := m.Relayout(key, 1, 1, next); err != nil || !changed {
		t.Fatal("relayout off the old layout", changed, err)
	}
	if err = m.Step(ctx, key); err != nil {
		t.Fatal("apply the host table layout", err)
	}
	if _, err = m.Inspect(ctx, key); err != nil {
		t.Fatal("readback", err)
	}
	moved, err := netlink.LinkByName(name)
	if err != nil || moved.Attrs().Index != link.Attrs().Index || routes(unix.RT_TABLE_MAIN) != 0 || routes(hostTable(spec)) != 1 {
		t.Fatal("the bridge route did not move to the host table on the same TUN", err)
	}
	if err = m.Desired(key, 2, 1, nil, 2); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		err := m.Step(ctx, key)
		if err == nil {
			break
		}
		if !errors.Is(err, reconcile.ErrPending) || i == 3 {
			t.Fatal("native remove", err)
		}
	}
}

// In an isolated namespace: the bridge routes go on the same TUN device in
// place and come off it again, and the readback holds each time. Two TUNs
// of one server bridged to the same third network (lab B5 2026-12-07: jay4
// held n2 and n3, both bridged to n1) each route it in their own host table,
// looked up from their own pools. A main-table bridge route an earlier build
// left on the device goes when the layout is applied again.
func TestRealBoundaryTunnelBridgeRoutes(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("requires the documented isolated network namespace and rollback plan")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || host == current || os.Geteuid() != 0 {
		t.Fatal("refusing kernel mutation outside isolated privileged namespace", host, current, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	owner := "cluster/bridge-test"
	m, err := OpenTunnelManager(filepath.Join(t.TempDir(), "tunnel.db"), owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	type tun struct {
		key   string
		spec  TunnelSpec
		pools []netip.Prefix
		name  string
	}
	tuns := []*tun{
		{key: "network/tun/bridge-routes", spec: TunnelSpec{Schema: 1, Owner: owner, Network: "tenant/t/network/n", MTU: 1280, RouteMetric: 100,
			Addresses: []netip.Prefix{netip.MustParsePrefix("198.19.90.1/32")}, Routes: []netip.Prefix{netip.MustParsePrefix("198.19.91.0/28")}},
			pools: []netip.Prefix{netip.MustParsePrefix("198.19.89.0/28")}},
		{key: "network/tun/bridge-routes-2", spec: TunnelSpec{Schema: 1, Owner: owner, Network: "tenant/u/network/m", MTU: 1280, RouteMetric: 100,
			Addresses: []netip.Prefix{netip.MustParsePrefix("198.19.93.1/32")}, Routes: []netip.Prefix{netip.MustParsePrefix("198.19.94.0/28")}},
			pools: []netip.Prefix{netip.MustParsePrefix("198.19.88.0/28")}},
	}
	for _, x := range tuns {
		_, id, err := m.driver.parameters(x.key, reconcile.Operation{Target: reconcile.Resource{Present: true, Generation: 1, Spec: encodeTunnel(t, x.spec)}})
		if err != nil {
			t.Fatal(err)
		}
		x.name = id.name
	}
	bridge := netip.MustParsePrefix("198.19.95.0/28")
	routes := func(link netlink.Link, table int) int {
		t.Helper()
		rows, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{LinkIndex: link.Attrs().Index, Dst: prefixNet(bridge), Table: table}, netlink.RT_FILTER_OIF|netlink.RT_FILTER_DST|netlink.RT_FILTER_TABLE)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	apply := func(x *tun, next TunnelSpec, relayout bool) netlink.Link {
		t.Helper()
		if relayout {
			if changed, err := m.Relayout(x.key, 1, 1, next); err != nil || !changed {
				t.Fatal("relayout", changed, err)
			}
		} else if err := m.Desired(x.key, 1, 1, &next, 2); err != nil {
			t.Fatal(err)
		}
		if err := m.Step(ctx, x.key); err != nil {
			t.Fatal("native apply", err)
		}
		if _, err := m.Inspect(ctx, x.key); err != nil {
			t.Fatal("readback", err)
		}
		link, err := netlink.LinkByName(x.name)
		if err != nil {
			t.Fatal(err)
		}
		return link
	}
	a, b := tuns[0], tuns[1]
	first := apply(a, a.spec, false)
	apply(b, b.spec, false)
	if routes(first, hostTable(a.spec)) != 0 || routes(first, unix.RT_TABLE_MAIN) != 0 {
		t.Fatal("bridge route before the bridge")
	}
	openA := WithBridgeRoutes(a.spec, []netip.Prefix{bridge}, a.pools)
	open := apply(a, openA, true)
	if open.Attrs().Index != first.Attrs().Index || routes(open, hostTable(a.spec)) != 1 || routes(open, unix.RT_TABLE_MAIN) != 0 {
		t.Fatal("bridge route not added in place in the host table")
	}
	other := apply(b, WithBridgeRoutes(b.spec, []netip.Prefix{bridge}, b.pools), true)
	if routes(other, hostTable(b.spec)) != 1 || routes(open, hostTable(a.spec)) != 1 {
		t.Fatal("the second TUN bridged to the same network did not get its own route")
	}
	// An earlier build's main-table bridge route on the device is pruned.
	left := routeFor(open, bridge, a.spec)
	if err := netlink.RouteAdd(&left); err != nil {
		t.Fatal(err)
	}
	if err := m.Desired(a.key, 1, 1, &openA, 2); err != nil {
		t.Fatal(err)
	}
	if err := m.Step(ctx, a.key); err != nil {
		t.Fatal("apply over the left main-table route", err)
	}
	if routes(open, unix.RT_TABLE_MAIN) != 0 {
		t.Fatal("left main-table bridge route stayed")
	}
	closed := apply(a, a.spec, true)
	if closed.Attrs().Index != first.Attrs().Index || routes(closed, hostTable(a.spec)) != 0 || routes(other, hostTable(b.spec)) != 1 {
		t.Fatal("bridge route not removed in place, or removed from the other TUN")
	}
	apply(b, b.spec, true)
	for _, x := range tuns {
		if err := m.Desired(x.key, 2, 1, nil, 2); err != nil {
			t.Fatal(err)
		}
		for i := 0; ; i++ {
			err := m.Step(ctx, x.key)
			if err == nil {
				break
			}
			if !errors.Is(err, reconcile.ErrPending) || i == 3 {
				t.Fatal("native remove", err)
			}
		}
	}
}

// In an isolated namespace: a TUN whose device is deleted behind sfcd's
// back (lab 2026-12-07: a start-up sweep removed jay4's b5a/n2 TUN) while
// its own nft table and host rules stay is made again by the next pass,
// across a restart, under the same name. A foreign device of that name
// is never adopted.
func TestRealBoundaryTunnelDeletedDeviceIsRestored(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("requires the documented isolated network namespace and rollback plan")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || host == current || os.Geteuid() != 0 {
		t.Fatal("refusing kernel mutation outside isolated privileged namespace", host, current, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	spec := WithBridgeRoutes(TunnelSpec{Schema: 1, Owner: "cluster/restore", Network: "tenant/t/network/n", MTU: 1280, RouteMetric: 100,
		Addresses: []netip.Prefix{netip.MustParsePrefix("198.19.70.1/32")}, Routes: []netip.Prefix{netip.MustParsePrefix("198.19.71.0/28")}},
		[]netip.Prefix{netip.MustParsePrefix("198.19.75.0/28")}, []netip.Prefix{netip.MustParsePrefix("198.19.69.0/28")})
	path, key := filepath.Join(t.TempDir(), "tunnel.db"), "network/tun/restore"
	m, err := OpenTunnelManager(path, spec.Owner)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Desired(key, 1, 1, &spec, 2); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(ctx, key); err != nil {
		t.Fatal(err)
	}
	name, _ := TunnelDeviceName(key, 1, spec)
	link, err := netlink.LinkByName(name)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Close(); err != nil { // sfcd stops, the device is removed
		t.Fatal(err)
	}
	if err = netlink.LinkDel(link); err != nil {
		t.Fatal(err)
	}
	if m, err = OpenTunnelManager(path, spec.Owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	for i := 0; ; i++ {
		err = m.Step(ctx, key)
		if _, lerr := netlink.LinkByName(name); err == nil && lerr == nil {
			break
		}
		if i == 3 {
			t.Fatal("the deleted TUN was not made again", err)
		}
	}
	if _, err = m.Inspect(ctx, key); err != nil {
		t.Fatal("readback after restore", err)
	}
	again, _ := netlink.LinkByName(name)
	rows, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{LinkIndex: again.Attrs().Index, Table: hostTable(spec)}, netlink.RT_FILTER_OIF|netlink.RT_FILTER_TABLE)
	if err != nil || len(rows) != 1 {
		t.Fatal("host table route after restore", rows, err)
	}
	if err = m.Desired(key, 2, 1, nil, 2); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		err := m.Step(ctx, key)
		if err == nil {
			break
		}
		if !errors.Is(err, reconcile.ErrPending) || i == 3 {
			t.Fatal("native remove", err)
		}
	}
}
