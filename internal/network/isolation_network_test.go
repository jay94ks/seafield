// SPDX-License-Identifier: Apache-2.0

package network

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/netip"
	"os"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/google/nftables/expr"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// sameTenantNetworksFixture is lab B5 (2026-12-07, jay4) in small: tenant
// first has two networks on this server, n2 (Bridge md0…, pool 10.1.0.0/24,
// a remote member's 10.4.0.0/24 through its TUN) and n3 (Bridge md2…,
// 10.3.0.0/24); tenant second has md1…. n2 has an open virtual bridge
// through its TUN to second's pool.
func sameTenantNetworksFixture(t *testing.T) (IsolationSpec, IsolationAcross) {
	t.Helper()
	n2, n3, remote, other := netip.MustParsePrefix("10.1.0.0/24"), netip.MustParsePrefix("10.3.0.0/24"), netip.MustParsePrefix("10.4.0.0/24"), netip.MustParsePrefix("10.2.0.0/24")
	s := IsolationSpec{Schema: 1, Owner: engine.Owner([32]byte{1}, [32]byte{2}),
		Prefixes: []TenantPrefix{{"first", n2}, {"first", n3}, {"first", remote}, {"second", other}},
		Bridges: []IsolationBridge{
			{Tenant: "first", Device: "md0123456789ab", Managed: true, Prefixes: []netip.Prefix{n2}, Network: []netip.Prefix{remote, n2}},
			{Tenant: "second", Device: "md1123456789ab", Managed: true, Prefixes: []netip.Prefix{other}, Network: []netip.Prefix{other}},
			{Tenant: "first", Device: "md2123456789ab", Managed: true, Prefixes: []netip.Prefix{n3}, Network: []netip.Prefix{n3}},
		},
		Tunnels: []IsolationTunnel{{Tenant: "first", Device: "mt2123456789ab", Prefixes: []netip.Prefix{remote}}},
	}
	s, err := NormalizeIsolation(s)
	if err != nil {
		t.Fatal(err)
	}
	return s, IsolationAcross{Bridge: "md0123456789ab", Tunnel: "mt2123456789ab", Prefixes: []netip.Prefix{other}, Start: true, Protocol: unix.IPPROTO_TCP, Ports: []RoutePortRange{{First: 80, Last: 80}}}
}

func TestIsolationNetworkNormalizes(t *testing.T) {
	s, _ := sameTenantNetworksFixture(t)
	if !slices.Equal(s.Bridges[0].Network, []netip.Prefix{netip.MustParsePrefix("10.1.0.0/24"), netip.MustParsePrefix("10.4.0.0/24")}) {
		t.Fatal("network not sorted", s.Bridges[0].Network)
	}
	again := s
	again.Bridges = slices.Clone(s.Bridges)
	again.Bridges[0].Network = append(slices.Clone(s.Bridges[0].Network), s.Bridges[0].Network...)
	if got, err := NormalizeIsolation(again); err != nil || !slices.Equal(got.Bridges[0].Network, s.Bridges[0].Network) {
		t.Fatal("duplicates", got.Bridges[0].Network, err)
	}
	for _, bad := range []netip.Prefix{{}, netip.MustParsePrefix("10.1.0.1/24"), netip.MustParsePrefix("0.0.0.0/0")} {
		b := s
		b.Bridges = slices.Clone(s.Bridges)
		b.Bridges[0].Network = []netip.Prefix{bad}
		if _, err := NormalizeIsolation(b); err == nil {
			t.Fatal("accepted network prefix", bad)
		}
	}
}

// Each Bridge drops its tenant's addresses outside its own network, after
// its open-bridge and route exceptions and before the other tenants' drop;
// the set holds exactly its network.
func TestIsolationNetworkDropsTheTenantsOtherNetworks(t *testing.T) {
	s, a := sameTenantNetworksFixture(t)
	s.Across = []IsolationAcross{a}
	s, err := NormalizeIsolation(s)
	if err != nil {
		t.Fatal(err)
	}
	firewall := isolationRules(s)
	tenants := isolationTenants(s)
	for index, b := range s.Bridges {
		own := slices.Index(tenants, b.Tenant)
		for _, direction := range []string{"out_", "in_"} {
			across, network, foreign := -1, -1, -1
			for i, rule := range firewall.rules[fmtIsolationChain(direction, index)] {
				var lookups []*expr.Lookup
				tunnel := false
				for _, e := range rule.Exprs {
					switch v := e.(type) {
					case *expr.Lookup:
						lookups = append(lookups, v)
					case *expr.Cmp:
						tunnel = tunnel || bytes.HasPrefix(v.Data, []byte(a.Tunnel))
					}
				}
				verdict := rule.Exprs[len(rule.Exprs)-1].(*expr.Verdict)
				switch {
				case tunnel && across < 0:
					across = i
				case verdict.Kind == expr.VerdictDrop && len(lookups) == 2 && !lookups[0].Invert && lookups[1].Invert &&
					lookups[0].SetName == isolationSetName("own", own, false) && lookups[1].SetName == isolationSetName("net", index, false):
					network = i
				case verdict.Kind == expr.VerdictDrop && len(lookups) == 2 && lookups[0].SetName == isolationSetName("all", -1, false) && foreign < 0:
					foreign = i
				}
			}
			if network < 0 || foreign < 0 || network > foreign {
				t.Fatal(b.Device, direction, "no own-network drop before the other tenants' drop", network, foreign)
			}
			if b.Device == a.Bridge && (across < 0 || across > network) {
				t.Fatal(direction, "the open bridge comes after the own-network drop", across, network)
			}
		}
	}
	sets := map[string]nftSet{}
	for _, set := range isolationSets(s, firewall.table) {
		sets[set.set.Name] = set
	}
	for index, b := range s.Bridges {
		set, ok := sets[isolationSetName("net", index, false)]
		if !ok || !reflect.DeepEqual(set.elements, intervalElements(b.Network)) {
			t.Fatal(b.Device, "network set", set.elements)
		}
	}
	// n2 and n3 share the tenant set, which alone let a2↔a3 through.
	n2, n3 := isolationSetName("net", 0, false), isolationSetName("net", 2, false)
	if reflect.DeepEqual(sets[n2].elements, sets[n3].elements) {
		t.Fatal("two networks of one tenant got the same set")
	}
}

// Without Network (a spec from an earlier build) a Bridge keeps the
// tenant-wide rule and its rules' mark; a network's prefixes are elements,
// so a member joining or leaving changes no rule.
func TestIsolationNetworkShape(t *testing.T) {
	s, _ := sameTenantNetworksFixture(t)
	earlier := s
	earlier.Bridges = slices.Clone(s.Bridges)
	for i := range earlier.Bridges {
		earlier.Bridges[i].Network = nil
	}
	if _, ok := isolationRules(earlier).rules[fmtIsolationChain("out_", 0)]; !ok {
		t.Fatal("chain")
	}
	for _, set := range isolationSets(earlier, isolationRules(earlier).table) {
		if set.set.Name[:3] == "net" {
			t.Fatal("a spec without networks got a network set", set.set.Name)
		}
	}
	plain := earlier
	plain.Bridges = slices.Clone(earlier.Bridges)
	if !bytes.Equal(isolationShapeAlias(earlier), isolationShapeAlias(plain)) {
		t.Fatal("alias")
	}
	if bytes.Equal(isolationShapeAlias(earlier), isolationShapeAlias(s)) {
		t.Fatal("adding the network rules kept the mark: the table would not be replaced")
	}
	joined := s
	joined.Prefixes = append(slices.Clone(s.Prefixes), TenantPrefix{"first", netip.MustParsePrefix("10.5.0.0/24")})
	joined.Bridges = slices.Clone(s.Bridges)
	joined.Bridges[0].Network = append(slices.Clone(s.Bridges[0].Network), netip.MustParsePrefix("10.5.0.0/24"))
	joined.Tunnels = slices.Clone(s.Tunnels)
	joined.Tunnels[0].Prefixes = append(slices.Clone(s.Tunnels[0].Prefixes), netip.MustParsePrefix("10.5.0.0/24"))
	joined, err := NormalizeIsolation(joined)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(isolationShapeAlias(s), isolationShapeAlias(joined)) || isolationRuleCount(isolationRules(s)) != isolationRuleCount(isolationRules(joined)) {
		t.Fatal("a member joining changed the rules")
	}
}

// Host paths (the gateway, managed DNS, ingress listeners) are input and
// output, not forward: the own-network drop is only in the Bridges' forward
// chains.
func TestIsolationNetworkLeavesHostPaths(t *testing.T) {
	s, _ := sameTenantNetworksFixture(t)
	firewall := isolationRules(s)
	for _, chain := range firewall.chains {
		for _, rule := range firewall.rules[chain.Name] {
			for _, e := range rule.Exprs {
				if l, ok := e.(*expr.Lookup); ok && len(l.SetName) > 3 && l.SetName[:3] == "net" {
					if chain.Name[:min(len(chain.Name), 4)] != "out_" && chain.Name[:min(len(chain.Name), 3)] != "in_" {
						t.Fatal("network rule outside a Bridge's forward chain", chain.Name)
					}
				}
			}
		}
	}
}

// In an isolated namespace: the kernel takes the network sets, reads them
// back, the table moves from an earlier build's spec to them, and a member
// joining is a set change in place.
func TestRealBoundaryIsolationNetwork(t *testing.T) {
	host, authority := os.Getenv("SFC_KERNEL_HOST_NETNS"), os.Getenv("SFC_KERNEL_TEST_OWNER")
	if host == "" {
		t.Skip("owned isolated network namespace and prior rollback plan required")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || current == host || authority == "" || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host nft mutation", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	s, a := sameTenantNetworksFixture(t)
	s.Owner = engine.Owner(sha256.Sum256([]byte(authority+"/cluster")), sha256.Sum256([]byte(authority+"/node")))
	s.Across = []IsolationAcross{a}
	if s, err = NormalizeIsolation(s); err != nil {
		t.Fatal(err)
	}
	earlier := s
	earlier.Bridges = slices.Clone(s.Bridges)
	for i := range earlier.Bridges {
		earlier.Bridges[i].Network = nil
	}
	joined := s
	joined.Prefixes = append(slices.Clone(s.Prefixes), TenantPrefix{"first", netip.MustParsePrefix("10.5.0.0/24")})
	joined.Bridges = slices.Clone(s.Bridges)
	joined.Bridges[0].Network = append(slices.Clone(s.Bridges[0].Network), netip.MustParsePrefix("10.5.0.0/24"))
	if joined, err = NormalizeIsolation(joined); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, candidate := range []IsolationSpec{joined, s, earlier} {
			if RemoveIsolation(context.Background(), candidate) == nil {
				break
			}
		}
	})
	if err := ApplyIsolation(ctx, nil, earlier, true); err != nil {
		t.Fatal(err)
	}
	if err := ApplyIsolation(ctx, &earlier, s, false); err != nil {
		t.Fatal("to the network rules", err)
	}
	if err := ApplyIsolation(ctx, nil, s, false); err != nil {
		t.Fatal("readback", err)
	}
	before := isolationRuleHandles(t, s)
	if err := ApplyIsolation(ctx, &s, joined, false); err != nil {
		t.Fatal("join", err)
	}
	if after := isolationRuleHandles(t, joined); len(after) != len(before) {
		t.Fatal("a join replaced rules", before, after)
	} else {
		for chain, handles := range before {
			if !slices.Equal(handles, after[chain]) {
				t.Fatal("a join replaced rules in", chain)
			}
		}
	}
	if err := RemoveIsolation(ctx, joined); err != nil {
		t.Fatal(err)
	}
}

// Lab B5 in an owned namespace, with packets: tenant first's n2 (Bridge
// md0…, a container and a service) and n3 (md2…, a container and the same
// service, attached to both), tenant second (md1…), and n2's remote member
// behind its TUN (mt2…). The service stands for a compose service on two
// networks of one app too: an app's networks are apart the same way.
func TestRealBoundaryIsolationNetworkPackets(t *testing.T) {
	host := os.Getenv("SFC_KERNEL_HOST_NETNS")
	if host == "" {
		t.Skip("owned isolated network namespace required")
	}
	current, err := os.Readlink("/proc/self/ns/net")
	if err != nil || current == host || os.Geteuid() != 0 {
		t.Fatal("refuse unowned/host nft mutation", err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	origin, err := netns.Get()
	if err != nil {
		t.Fatal(err)
	}
	defer origin.Close()
	defer netns.Set(origin)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	mk := func() netns.NsHandle {
		h, err := netns.New()
		must(err)
		lo, _ := netlink.LinkByName("lo")
		must(netlink.LinkSetUp(lo))
		return h
	}
	c2, c3, cs, remote, svc := mk(), mk(), mk(), mk(), mk()
	server := mk()
	for _, h := range []netns.NsHandle{c2, c3, cs, remote, svc, server} {
		defer h.Close()
	}
	addr := func(link netlink.Link, cidr string) {
		t.Helper()
		a, err := netlink.ParseAddr(cidr)
		must(err)
		must(netlink.AddrAdd(link, a))
		must(netlink.LinkSetUp(link))
	}
	bridge := func(name, cidr string) {
		must(netlink.LinkAdd(&netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: name}}))
		addr(mustLink(t, name), cidr)
	}
	// attach puts a veth into ns with cidr (default route via gw when set);
	// its server end joins master, or, without one, carries hostCIDR.
	n := 0
	attach := func(master, hostCIDR string, ns netns.NsHandle, cidr, gw string) {
		t.Helper()
		n++
		name, peer := fmt.Sprintf("vh%d", n), fmt.Sprintf("vp%d", n)
		if master == "" {
			name = "mt2123456789ab"
		}
		must(netlink.LinkAdd(&netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: name}, PeerName: peer}))
		l := mustLink(t, name)
		if master != "" {
			must(netlink.LinkSetMaster(l, mustLink(t, master)))
			must(netlink.LinkSetUp(l))
		} else {
			addr(l, hostCIDR)
		}
		must(netlink.LinkSetNsFd(mustLink(t, peer), int(ns)))
		must(netns.Set(ns))
		p := mustLink(t, peer)
		addr(p, cidr)
		if gw != "" {
			must(netlink.RouteAdd(&netlink.Route{LinkIndex: p.Attrs().Index, Gw: net.ParseIP(gw)}))
		}
		must(netns.Set(server))
	}
	bridge("md0123456789ab", "10.1.0.1/24")
	bridge("md1123456789ab", "10.2.0.1/24")
	bridge("md2123456789ab", "10.3.0.1/24")
	attach("md0123456789ab", "", c2, "10.1.0.2/24", "10.1.0.1")
	attach("md2123456789ab", "", c3, "10.3.0.2/24", "10.3.0.1")
	attach("md1123456789ab", "", cs, "10.2.0.2/24", "10.2.0.1")
	attach("md0123456789ab", "", svc, "10.1.0.3/24", "")
	attach("md2123456789ab", "", svc, "10.3.0.3/24", "")
	attach("", "192.0.2.1/30", remote, "10.4.0.2/24", "")
	must(netns.Set(remote))
	addr(mustLink(t, fmt.Sprintf("vp%d", n)), "192.0.2.2/30")
	// its containers' traffic comes from its pool, as through a real TUN
	must(netlink.RouteAdd(&netlink.Route{LinkIndex: mustLink(t, fmt.Sprintf("vp%d", n)).Attrs().Index, Gw: net.ParseIP("192.0.2.1"), Src: net.IPv4(10, 4, 0, 2)}))
	must(netns.Set(server))
	must(netlink.RouteAdd(&netlink.Route{LinkIndex: mustLink(t, "mt2123456789ab").Attrs().Index, Dst: &net.IPNet{IP: net.IPv4(10, 4, 0, 0), Mask: net.CIDRMask(24, 32)}}))
	must(os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644))

	listen := func(ns netns.NsHandle) {
		t.Helper()
		must(netns.Set(ns))
		ln, err := net.Listen("tcp4", "0.0.0.0:8080")
		must(netns.Set(server))
		must(err)
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				c.Close()
			}
		}()
	}
	for _, ns := range []netns.NsHandle{c2, c3, cs, remote, svc} {
		listen(ns)
	}
	reach := func(from netns.NsHandle, to string) bool {
		must(netns.Set(from))
		defer netns.Set(server)
		c, err := net.DialTimeout("tcp4", to+":8080", 500*time.Millisecond)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	type path struct {
		name string
		from netns.NsHandle
		to   string
		want bool
	}
	check := func(stage string, paths []path) {
		t.Helper()
		for _, p := range paths {
			if got := reach(p.from, p.to); got != p.want {
				t.Errorf("%s: %s: reached %v, want %v", stage, p.name, got, p.want)
			}
		}
	}

	s, _ := sameTenantNetworksFixture(t)
	earlier := s
	earlier.Bridges = slices.Clone(s.Bridges)
	for i := range earlier.Bridges {
		earlier.Bridges[i].Network = nil
	}
	must(ApplyIsolation(context.Background(), nil, earlier, true))
	t.Cleanup(func() {
		for _, candidate := range []IsolationSpec{s, earlier} {
			if RemoveIsolation(context.Background(), candidate) == nil {
				break
			}
		}
	})
	check("tenant-wide (before)", []path{
		{"n2 → n3 on one server (lab a2 → a3)", c2, "10.3.0.2", true},
		{"n3 → n2's remote member", c3, "10.4.0.2", true},
		{"n2 → other tenant", c2, "10.2.0.2", false},
	})
	must(ApplyIsolation(context.Background(), &earlier, s, false))
	check("per network", []path{
		{"n2 → n3 on one server", c2, "10.3.0.2", false},
		{"n3 → n2 on one server", c3, "10.1.0.2", false},
		{"n2 → its remote member (another server)", c2, "10.4.0.2", true},
		{"remote n2 member → n2", remote, "10.1.0.2", true},
		{"n3 → n2's remote member (another server)", c3, "10.4.0.2", false},
		{"remote n2 member → n3", remote, "10.3.0.2", false},
		{"n2 → other tenant", c2, "10.2.0.2", false},
		{"service on n2 and n3, from n2", c2, "10.1.0.3", true},
		{"service on n2 and n3, from n3", c3, "10.3.0.3", true},
	})
	// An open virtual bridge between n2 and n3 on a server in both: each
	// side's exception through its own Bridge in the other network.
	bridged := s
	bridged.Across = []IsolationAcross{
		{Bridge: "md0123456789ab", Tunnel: "md2123456789ab", Prefixes: []netip.Prefix{netip.MustParsePrefix("10.3.0.0/24")}, Start: true, Accept: true},
		{Bridge: "md2123456789ab", Tunnel: "md0123456789ab", Prefixes: []netip.Prefix{netip.MustParsePrefix("10.1.0.0/24")}, Start: true, Accept: true},
	}
	bridged, err = NormalizeIsolation(bridged)
	must(err)
	must(ApplyIsolation(context.Background(), &s, bridged, false))
	check("bridged", []path{
		{"n2 → n3 bridged", c2, "10.3.0.2", true},
		{"n3 → n2 bridged", c3, "10.1.0.2", true},
		{"n2 → other tenant", c2, "10.2.0.2", false},
		{"n3 → n2's remote member (not bridged through)", c3, "10.4.0.2", false},
	})
	must(ApplyIsolation(context.Background(), &bridged, s, false))
	check("bridge closed", []path{{"n2 → n3", c2, "10.3.0.2", false}})
	must(RemoveIsolation(context.Background(), s))
}
