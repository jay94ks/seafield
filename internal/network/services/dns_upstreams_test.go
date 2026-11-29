// SPDX-License-Identifier: Apache-2.0

package services

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/miekg/dns"
)

func TestTaskApp(t *testing.T) {
	for in, want := range map[string][3]string{
		"workload/task/shop/web/php/lan/0":         {"shop", "web", "php"},
		"workload/task/shop/web/php/node-a/r1/x/0": {"shop", "web", "php"},
		"workload/task/shop/web/php":               {"shop", "web", "php"},
		"workload/task/shop/web":                   {"", "", ""},
		"origin":                                   {"", "", ""},
		"workload/task/Shop/web/x":                 {"", "", ""},
	} {
		if tn, app, svc := taskApp(in); [3]string{tn, app, svc} != want {
			t.Fatal(in, tn, app, svc)
		}
	}
}

func TestValidOwnUpstreams(t *testing.T) {
	ap := netip.MustParseAddrPort
	for _, c := range []struct {
		p  ManagedDNSPolicy
		ok bool
	}{
		{ManagedDNSPolicy{Upstreams: []netip.AddrPort{}}, true},
		{ManagedDNSPolicy{Upstreams: []netip.AddrPort{ap("1.1.1.1:53")}}, false},
		{ManagedDNSPolicy{UpstreamMode: UpstreamsOwn, Upstreams: []netip.AddrPort{ap("1.1.1.1:53"), ap("[2606:4700:4700::1111]:5353")}}, true},
		{ManagedDNSPolicy{UpstreamMode: UpstreamsOwn, Upstreams: []netip.AddrPort{}}, true},
		{ManagedDNSPolicy{UpstreamMode: UpstreamsOwn, Upstreams: []netip.AddrPort{ap("10.0.0.1:53")}}, false},
		{ManagedDNSPolicy{UpstreamMode: UpstreamsOwn, Upstreams: []netip.AddrPort{ap("1.1.1.1:53"), ap("1.1.1.1:53")}}, false},
		{ManagedDNSPolicy{UpstreamMode: "other", Upstreams: []netip.AddrPort{}}, false},
	} {
		if validOwnUpstreams(c.p) != c.ok {
			t.Fatal(c.p)
		}
	}
}

// The forward list comes from the lookup for the asking origin, not the
// view's configured list; an empty list refuses outside names, and a
// member gateway never becomes an upstream.
func TestDNSAnswerForUsesTheLookup(t *testing.T) {
	d := newDNSFixture(t)
	d = publishDNS(t, d, d.cfg, 190)
	gateway := d.f.a.AddressBook().Checkpoint().Pools[0].Gateway
	var asked [][2]string
	lookup := func(list ...netip.AddrPort) DNSUpstreamLookup {
		return func(tenant, app, _ string) []netip.AddrPort {
			asked = append(asked, [2]string{tenant, app})
			return list
		}
	}
	d, h, raw := startDNS(t, d, "public.example.", dns.TypeA, 200)
	out, e := d.m.AnswerFor(d.f.c, d.f.n, d.f.a, h, raw, d.clock(200), lookup())
	if e != nil || out.Forward != nil || out.Response == nil || out.Response.Rcode != dns.RcodeRefused || out.Response.RecursionAvailable {
		t.Fatal("empty lookup forwarded", e)
	}
	if d.m, e = d.m.Release(h, d.clock(200)); e != nil {
		t.Fatal(e)
	}
	one := netip.MustParseAddrPort("1.1.1.1:53")
	d, h, raw = startDNS(t, d, "public.example.", dns.TypeA, 200)
	out, e = d.m.AnswerFor(d.f.c, d.f.n, d.f.a, h, raw, d.clock(200), lookup(netip.AddrPortFrom(gateway, 53), one, one))
	if e != nil || out.Forward == nil || !slices.Equal(out.Forward.Upstreams(), []netip.AddrPort{one}) {
		t.Fatal("lookup list not used", e)
	}
	if _, e := out.Forward.Exchange(d.cfg.Upstreams[0], 1); e == nil {
		t.Fatal("the view's list was still accepted")
	}
	if len(asked) != 2 || asked[0] != [2]string{"", ""} {
		t.Fatal(asked)
	}
}
