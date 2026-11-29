// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"net"
	"net/netip"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/google/nftables"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
)

// Three namespaces: a container (10.254.1.2 behind the system bridge
// device), this server, and "the internet" behind an uplink. The internet
// side has no route back to 10.254/16, so only a masqueraded connection
// gets an answer. With the system network's isolation table in place, the
// cluster app reaches a public address only once SetClusterAppNAT holds its
// forward; a private address behind the same uplink stays out of reach, and
// so does a workspace container's own address.
func TestEgressReachesOnlyListedAddresses(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	origin, err := netns.Get()
	if err != nil {
		t.Skip(err)
	}
	defer origin.Close()
	defer netns.Set(origin)
	mk := func() netns.NsHandle {
		h, err := netns.New() // also switches this thread into it
		if err != nil {
			t.Skip("no network namespace:", err)
		}
		lo, _ := netlink.LinkByName("lo")
		_ = netlink.LinkSetUp(lo)
		return h
	}
	world, app, other := mk(), mk(), mk()
	host := mk() // the thread stays here: the server
	for _, h := range []netns.NsHandle{world, app, other, host} {
		defer h.Close()
	}
	const bridgeDev, otherDev = "md0123456789ab", "md1123456789ab"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	addr := func(link netlink.Link, cidr string) {
		t.Helper()
		a, err := netlink.ParseAddr(cidr)
		must(err)
		must(netlink.AddrAdd(link, a))
		must(netlink.LinkSetUp(link))
	}
	// veth pair: hostName stays here, peer moves into ns with cidr and a default route via gw
	pair := func(hostName, hostCIDR string, ns netns.NsHandle, peerCIDR, gw string) {
		t.Helper()
		peer := hostName + "p"
		must(netlink.LinkAdd(&netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: hostName}, PeerName: peer}))
		l, err := netlink.LinkByName(hostName)
		must(err)
		addr(l, hostCIDR)
		p, err := netlink.LinkByName(peer)
		must(err)
		must(netlink.LinkSetNsFd(p, int(ns)))
		must(netns.Set(ns))
		p, err = netlink.LinkByName(peer)
		must(err)
		addr(p, peerCIDR)
		if gw != "" {
			must(netlink.RouteAdd(&netlink.Route{LinkIndex: p.Attrs().Index, Gw: net.ParseIP(gw)}))
		}
		must(netns.Set(host))
	}
	pair(bridgeDev, "10.254.1.1/24", app, "10.254.1.2/24", "10.254.1.1")
	pair(otherDev, "10.40.0.1/24", other, "10.40.0.2/24", "10.40.0.1")
	pair("uplink", "8.8.8.1/24", world, "8.8.8.8/24", "")
	// the world also answers on a private address behind the same uplink
	must(netns.Set(world))
	wl, err := netlink.LinkByName("uplinkp")
	must(err)
	a, _ := netlink.ParseAddr("192.168.77.7/32")
	must(netlink.AddrAdd(wl, a))
	must(netns.Set(host))
	must(netlink.RouteAdd(&netlink.Route{LinkIndex: mustLink(t, "uplink").Attrs().Index, Dst: &net.IPNet{IP: net.IPv4(192, 168, 77, 7), Mask: net.CIDRMask(32, 32)}, Gw: net.ParseIP("8.8.8.8")}))
	must(os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0o644))

	listen := func(ns netns.NsHandle, at string) {
		t.Helper()
		must(netns.Set(ns))
		ln, err := net.Listen("tcp4", at)
		must(netns.Set(host))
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
	listen(world, "0.0.0.0:8443")
	listen(other, "10.40.0.2:8443")
	dial := func(from netns.NsHandle, to string) error {
		must(netns.Set(from))
		defer netns.Set(host)
		c, err := net.DialTimeout("tcp4", to, 700*time.Millisecond)
		if err == nil {
			c.Close()
		}
		return err
	}

	spec, err := NormalizeIsolation(IsolationSpec{Schema: 1, Owner: engine.Owner([32]byte{7}, [32]byte{8}),
		Prefixes: []TenantPrefix{{SystemIsolationTenant, netip.MustParsePrefix("10.254.1.0/24")}, {"ws", netip.MustParsePrefix("10.40.0.0/24")}},
		Bridges: []IsolationBridge{
			{Tenant: SystemIsolationTenant, Device: bridgeDev, Managed: true, Prefixes: []netip.Prefix{netip.MustParsePrefix("10.254.1.0/24")}},
			{Tenant: "ws", Device: otherDev, Managed: true, Prefixes: []netip.Prefix{netip.MustParsePrefix("10.40.0.0/24")}},
		}})
	must(err)
	must(ApplyIsolation(context.Background(), nil, spec, true))

	if dial(app, "8.8.8.8:8443") == nil {
		t.Fatal("reached the internet before the egress exception")
	}
	f := []ClusterAppForward{{Cluster: netip.MustParseAddr("10.254.0.2"), Pool: netip.MustParseAddr("10.254.1.2")}}
	must(SetClusterAppNAT(f))
	if dial(app, "8.8.8.8:8443") == nil {
		t.Fatal("the address forward alone let the cluster app out")
	}
	clusterApp := EgressSource{Source: netip.MustParseAddr("10.254.1.2"), Allow: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, Deny: EgressNonPublic()}
	must(SetEgress([]EgressSource{clusterApp}))
	if err := dial(app, "8.8.8.8:8443"); err != nil {
		t.Fatal("public address with the egress exception:", err)
	}
	if dial(app, "192.168.77.7:8443") == nil {
		t.Error("reached a private address through the egress exception")
	}
	if dial(app, "10.40.0.2:8443") == nil {
		t.Error("reached a workspace container through the egress exception")
	}
	if dial(other, "8.8.8.8:8443") == nil {
		t.Error("a workspace container got the cluster app's egress")
	}
	// A workspace container with its own list: only the listed address,
	// and a deny beats an allow.
	ws := EgressSource{Source: netip.MustParseAddr("10.40.0.2"), Allow: []netip.Prefix{netip.MustParsePrefix("8.8.8.8/32"), netip.MustParsePrefix("192.168.77.0/24")}, Deny: []netip.Prefix{netip.MustParsePrefix("192.168.77.7/32")}}
	must(SetEgress([]EgressSource{clusterApp, ws}))
	if err := dial(other, "8.8.8.8:8443"); err != nil {
		t.Error("workspace container to its listed address:", err)
	}
	if dial(other, "192.168.77.7:8443") == nil {
		t.Error("workspace container reached a denied address")
	}
	if dial(other, "10.254.1.2:8443") == nil {
		t.Error("workspace container reached the system bridge")
	}
	if err := dial(app, "8.8.8.8:8443"); err != nil {
		t.Error("cluster app after another source was added:", err)
	}
	// A resolved host opens only until its time ends; the kernel drops
	// the element without sfcd.
	must(SetEgress([]EgressSource{clusterApp, {Source: ws.Source, Hosts: []EgressHost{{Addr: netip.MustParseAddr("8.8.8.8"), Until: time.Now().Add(3 * time.Second)}}}}))
	if err := dial(other, "8.8.8.8:8443"); err != nil {
		t.Error("workspace container to a resolved host:", err)
	}
	if dial(other, "192.168.77.7:8443") == nil {
		t.Error("workspace container reached an address that is not a resolved host")
	}
	time.Sleep(4 * time.Second)
	if dial(other, "8.8.8.8:8443") == nil {
		t.Error("workspace container reached a resolved host after its time ended")
	}
	must(SetEgress([]EgressSource{clusterApp}))
	if dial(other, "8.8.8.8:8443") == nil {
		t.Error("workspace container reached the internet after its list was removed")
	}
	must(SetEgress(nil))
	if dial(app, "8.8.8.8:8443") == nil {
		t.Error("reached the internet after the egress table was removed")
	}
	must(SetClusterAppNAT(nil))
	if present, _, err := egressState(&nftables.Conn{}, nil, time.Now()); err != nil || present {
		t.Error("egress table left behind", err)
	}
}

func mustLink(t *testing.T, name string) netlink.Link {
	t.Helper()
	l, err := netlink.LinkByName(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestEgressPublicLeavesOutPrivateAndClusterRanges(t *testing.T) {
	for addr, want := range map[string]bool{"8.8.8.8": true, "104.16.56.10": true, "10.254.0.2": false, "192.168.1.1": false, "172.20.0.1": false, "100.64.0.1": false, "169.254.1.1": false, "127.0.0.1": false, "224.0.0.1": false, "2606:4700::1": false} {
		if got := EgressPublic(netip.MustParseAddr(addr)); got != want {
			t.Error(addr, got)
		}
	}
}

func TestEgressPrefixesDropNestedAndElementsEndPastTheRange(t *testing.T) {
	got, err := egressPrefixes([]netip.Prefix{netip.MustParsePrefix("8.8.8.8/32"), netip.MustParsePrefix("8.8.0.0/16"), netip.MustParsePrefix("224.0.0.0/3")})
	if err != nil || len(got) != 2 || got[0].String() != "8.8.0.0/16" {
		t.Fatal(got, err)
	}
	e := egressElements(got)
	if len(e) != 3 || !e[1].IntervalEnd || netip.AddrFrom4([4]byte(e[1].Key)).String() != "8.9.0.0" || e[2].IntervalEnd {
		t.Fatal(e)
	}
	if _, err := egressPrefixes([]netip.Prefix{netip.MustParsePrefix("8.8.8.1/24")}); err == nil {
		t.Error("unmasked prefix accepted")
	}
	if _, err := normalizeEgress([]EgressSource{{Source: netip.MustParseAddr("2001:db8::1"), Allow: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}}}, time.Now()); err == nil {
		t.Error("IPv6 source accepted")
	}
}

func TestEgressHostsKeepTheLatestEndAndDropEnded(t *testing.T) {
	now := time.Unix(1000, 0)
	a, b := netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("1.1.1.1")
	got, err := egressHosts([]EgressHost{{a, now.Add(10 * time.Second)}, {a, now.Add(30*time.Second + 500*time.Millisecond)}, {b, now.Add(500 * time.Millisecond)}}, now)
	if err != nil || len(got) != 1 || got[0].Addr != a || !got[0].Until.Equal(now.Add(30*time.Second)) {
		t.Fatal(got, err)
	}
	if _, err := egressHosts([]EgressHost{{netip.MustParseAddr("2001:db8::1"), now.Add(time.Minute)}}, now); err == nil {
		t.Error("IPv6 host accepted")
	}
	// Hosts alone are something to let out.
	s, err := normalizeEgress([]EgressSource{{Source: netip.MustParseAddr("10.40.0.2"), Hosts: got}}, now)
	if err != nil || len(s) != 1 {
		t.Fatal(s, err)
	}
	_, sets, _, _ := egressRules(s, now)
	if len(sets) != 1 || !sets[0].set.HasTimeout || sets[0].set.Interval || len(sets[0].elements) != 1 || sets[0].elements[0].Timeout != 30*time.Second {
		t.Fatal(sets)
	}
}
