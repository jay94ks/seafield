// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"

	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/upstreamlog"
)

type egressRecorder struct {
	mu      sync.Mutex
	applied [][]network.EgressSource
	dropped map[netip.Addr][]netip.Prefix
}

func (e *egressRecorder) apply(s []network.EgressSource) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.applied = append(e.applied, s)
	return nil
}

func (e *egressRecorder) drop(a netip.Addr, p []netip.Prefix) (uint, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.dropped == nil {
		e.dropped = map[netip.Addr][]netip.Prefix{}
	}
	e.dropped[a] = append(e.dropped[a], p...)
	return uint(len(p)), nil
}

func (e *egressRecorder) hosts(source netip.Addr) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.applied) == 0 {
		return nil
	}
	var out []string
	for _, s := range e.applied[len(e.applied)-1] {
		if s.Source == source {
			for _, h := range s.Hosts {
				out = append(out, h.Addr.String())
			}
		}
	}
	return out
}

func testEgressCache(t *testing.T) (*egressDomains, *egressRecorder, *time.Time) {
	t.Helper()
	rec := &egressRecorder{}
	now := time.Unix(1_000_000, 0)
	c := newEgressDomains(rec.apply)
	c.drop, c.now = rec.drop, func() time.Time { return now }
	c.lookup = func(context.Context, string, []netip.AddrPort) (map[netip.Addr]time.Duration, error) {
		return nil, errors.New("no lookups in this test")
	}
	return c, rec, &now
}

func egressTestPlan(t *testing.T, source string, cluster, tenant netpolicy.LevelRecord) egressPlan {
	t.Helper()
	eff := netpolicy.Combine(netpolicy.Union,
		netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.Cluster}, Record: cluster},
		netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.Tenant, Tenant: "t"}, Record: tenant})
	return workspacePlan(netip.MustParseAddr(source), eff, []netip.AddrPort{netip.MustParseAddrPort("9.9.9.9:53")})
}

func answer(t *testing.T, qname string, rrs ...string) *dns.Msg {
	t.Helper()
	m := new(dns.Msg)
	m.SetQuestion(qname, dns.TypeA)
	m.Response = true
	for _, s := range rrs {
		rr, err := dns.NewRR(s)
		if err != nil {
			t.Fatal(err)
		}
		m.Answer = append(m.Answer, rr)
	}
	return m
}

func TestEgressCacheOpensAnsweredAddresses(t *testing.T) {
	c, rec, now := testEgressCache(t)
	src := netip.MustParseAddr("10.20.0.5")
	plan := egressTestPlan(t, src.String(),
		netpolicy.LevelRecord{Allow: []string{"nas.example.net"}, Deny: []string{"bad.cdn.example.com", "151.101.0.0/24"}},
		netpolicy.LevelRecord{Allow: []string{"api.example.com", "*.cdn.example.com"}})
	if len(plan.domains) != 3 || len(plan.source.Allow) != 0 {
		t.Fatal(plan)
	}
	if err := c.setPlans([]egressPlan{plan}); err != nil {
		t.Fatal(err)
	}

	// A public address opens for its TTL raised to 10s; a private one from
	// a tenant domain does not.
	m := answer(t, "API.example.com.", "api.example.com. 5 IN A 93.184.216.34", "api.example.com. 5 IN A 192.168.1.5")
	c.Observe(src, m)
	if got := rec.hosts(src); !slices.Equal(got, []string{"93.184.216.34"}) {
		t.Fatal(got)
	}
	if m.Answer[0].Header().Ttl != 5 {
		t.Error("ttl", m.Answer[0].Header().Ttl)
	}
	// A wildcard domain through a CNAME; a long TTL is cut to an hour in
	// the answer too.
	m = answer(t, "img.cdn.example.com.", "img.cdn.example.com. 7200 IN CNAME edge.example.org.", "edge.example.org. 7200 IN A 104.16.0.7", "other.example.org. 60 IN A 104.16.0.8")
	c.Observe(src, m)
	if got := rec.hosts(src); !slices.Equal(got, []string{"93.184.216.34", "104.16.0.7"}) {
		t.Fatal(got)
	}
	for _, rr := range m.Answer {
		if rr.Header().Ttl > 3600 {
			t.Error("ttl not cut", rr)
		}
	}
	// A denied name, a denied address, an unlisted name and another
	// source open nothing.
	n := len(rec.applied)
	c.Observe(src, answer(t, "bad.cdn.example.com.", "bad.cdn.example.com. 60 IN A 104.16.0.9"))
	c.Observe(src, answer(t, "x.cdn.example.com.", "x.cdn.example.com. 60 IN A 151.101.0.4"))
	c.Observe(src, answer(t, "www.example.com.", "www.example.com. 60 IN A 104.16.0.10"))
	c.Observe(netip.MustParseAddr("10.20.0.6"), answer(t, "api.example.com.", "api.example.com. 60 IN A 104.16.0.11"))
	if got := rec.hosts(src); len(rec.applied) != n || !slices.Equal(got, []string{"93.184.216.34", "104.16.0.7"}) {
		// x.cdn's record is kept (its name is allowed) but its address is
		// denied, so the table is not written again.
		t.Fatal(len(rec.applied), n, got)
	}
	// A cluster-level domain may resolve to a private address.
	c.Observe(src, answer(t, "nas.example.net.", "nas.example.net. 60 IN A 192.168.1.5"))
	if got := rec.hosts(src); !slices.Contains(got, "192.168.1.5") {
		t.Fatal(got)
	}

	// The same answer again soon keeps the table; the answer's TTL is
	// lowered to what the kernel still holds.
	n = len(rec.applied)
	*now = now.Add(2 * time.Second)
	m = answer(t, "api.example.com.", "api.example.com. 10 IN A 93.184.216.34")
	c.Observe(src, m)
	if len(rec.applied) != n || m.Answer[0].Header().Ttl != 8 {
		t.Fatal(len(rec.applied), n, m.Answer[0])
	}
	// Past a quarter of its TTL the time is extended.
	*now = now.Add(4 * time.Second)
	m = answer(t, "api.example.com.", "api.example.com. 60 IN A 93.184.216.34")
	c.Observe(src, m)
	if len(rec.applied) != n+1 || m.Answer[0].Header().Ttl != 60 {
		t.Fatal(len(rec.applied), n, m.Answer[0])
	}
	// Ended records are forgotten; the kernel already dropped them, so
	// the same plan does not rewrite the table, and a changed one is
	// written without them.
	*now = now.Add(2 * time.Hour)
	n = len(rec.applied)
	if err := c.setPlans([]egressPlan{plan}); err != nil || len(c.records) != 0 || len(rec.applied) != n {
		t.Fatal(err, c.records, len(rec.applied)-n)
	}
	plan.source.Allow = []netip.Prefix{netip.MustParsePrefix("8.8.8.8/32")}
	if err := c.setPlans([]egressPlan{plan}); err != nil {
		t.Fatal(err)
	}
	if got := rec.hosts(src); len(rec.applied) != n+1 || len(got) != 0 {
		t.Fatal("ended hosts written", got)
	}
}

func TestEgressCacheCutsFlowsOfNewDenies(t *testing.T) {
	c, rec, _ := testEgressCache(t)
	src := netip.MustParseAddr("10.20.0.5")
	plan := egressTestPlan(t, src.String(), netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"*.example.com", "8.8.8.8"}})
	if err := c.setPlans([]egressPlan{plan}); err != nil {
		t.Fatal(err)
	}
	c.Observe(src, answer(t, "api.example.com.", "api.example.com. 300 IN A 93.184.216.34"))
	if len(rec.dropped) != 0 {
		t.Fatal("flows cut without a deny", rec.dropped)
	}
	// The cluster denies the domain and 8.8.8.0/24: both lose their flows.
	plan = egressTestPlan(t, src.String(), netpolicy.LevelRecord{Deny: []string{"api.example.com", "8.8.8.0/24"}}, netpolicy.LevelRecord{Allow: []string{"*.example.com", "8.8.8.8"}})
	if err := c.setPlans([]egressPlan{plan}); err != nil {
		t.Fatal(err)
	}
	got := rec.dropped[src]
	if !slices.Contains(got, netip.MustParsePrefix("93.184.216.34/32")) || !slices.Contains(got, netip.MustParsePrefix("8.8.8.0/24")) {
		t.Fatal(got)
	}
	if h := rec.hosts(src); len(h) != 0 {
		t.Fatal("denied host still open", h)
	}
	// The same plan again cuts nothing new.
	before := len(rec.dropped[src])
	if err := c.setPlans([]egressPlan{plan}); err != nil || len(rec.dropped[src]) != before {
		t.Fatal(err, rec.dropped[src])
	}
	// A plan without the domain forgets its records.
	if err := c.setPlans([]egressPlan{egressTestPlan(t, src.String(), netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"8.8.8.8"}})}); err != nil {
		t.Fatal(err)
	}
	if len(c.records) != 0 {
		t.Fatal(c.records)
	}
}

func TestEgressCacheResolvesExactDomainsAndBacksOff(t *testing.T) {
	c, rec, now := testEgressCache(t)
	src := netip.MustParseAddr("10.20.0.5")
	var asked []string
	fail := true
	c.lookup = func(_ context.Context, name string, up []netip.AddrPort) (map[netip.Addr]time.Duration, error) {
		asked = append(asked, name)
		if len(up) != 1 || fail {
			return nil, errors.New("SERVFAIL")
		}
		return map[netip.Addr]time.Duration{netip.MustParseAddr("93.184.216.34"): 100 * time.Second}, nil
	}
	plan := egressTestPlan(t, src.String(), netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"api.example.com", "*.cdn.example.com"}})
	if err := c.setPlans([]egressPlan{plan}); err != nil {
		t.Fatal(err)
	}
	// Only the exact domain is looked up, now.
	if l := c.lookups; len(l) != 1 || l["api.example.com"] == nil || !l["api.example.com"].next.Equal(*now) {
		t.Fatal(l)
	}
	for i, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		c.resolveOnce("api.example.com")
		if got := c.lookups["api.example.com"].next.Sub(*now); got != want {
			t.Fatal(i, got)
		}
	}
	for range 10 {
		c.resolveOnce("api.example.com")
	}
	if got := c.lookups["api.example.com"].next.Sub(*now); got != time.Minute {
		t.Fatal("backoff past a minute", got)
	}
	if len(rec.hosts(src)) != 0 {
		t.Fatal("a failed lookup opened something")
	}
	fail = false
	c.resolveOnce("api.example.com")
	if got := rec.hosts(src); !slices.Equal(got, []string{"93.184.216.34"}) {
		t.Fatal(got)
	}
	// Asked again a tenth of the TTL before it ends.
	if got := c.lookups["api.example.com"].next.Sub(*now); got != 90*time.Second || c.lookups["api.example.com"].failures != 0 {
		t.Fatal(got)
	}
	if len(asked) != 14 {
		t.Fatal(asked)
	}
}

func (c *egressDomains) resolveOnce(name string) {
	hosts, err := c.lookup(context.Background(), name, c.lookups[name].upstreams)
	c.resolved(name, hosts, err)
}

// run asks a due name at once and again when a plan change wakes it.
func TestEgressCacheRunIsEventDriven(t *testing.T) {
	rec := &egressRecorder{}
	c := newEgressDomains(rec.apply)
	c.drop = rec.drop
	asked := make(chan string, 4)
	c.lookup = func(_ context.Context, name string, _ []netip.AddrPort) (map[netip.Addr]time.Duration, error) {
		asked <- name
		return map[netip.Addr]time.Duration{netip.MustParseAddr("93.184.216.34"): time.Hour}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	src := "10.20.0.5"
	if err := c.setPlans([]egressPlan{egressTestPlan(t, src, netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"api.example.com"}})}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"api.example.com", "www.example.com"} {
		select {
		case got := <-asked:
			if got != want {
				t.Fatal(got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("not asked", want)
		}
		if want == "api.example.com" {
			if err := c.setPlans([]egressPlan{egressTestPlan(t, src, netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"api.example.com", "www.example.com"}})}); err != nil {
				t.Fatal(err)
			}
		}
	}
	select {
	case got := <-asked:
		t.Fatal("asked again before the record ends", got)
	case <-time.After(200 * time.Millisecond):
	}
}

// lookupEgressName against a local server: the A records through a CNAME,
// and NXDOMAIN as a failure.
func TestLookupEgressName(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := dns.NewServeMux()
	mux.HandleFunc(".", func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		if r.Question[0].Name == "api.example.com." {
			for _, s := range []string{"api.example.com. 30 IN CNAME edge.example.org.", "edge.example.org. 20 IN A 93.184.216.34"} {
				rr, _ := dns.NewRR(s)
				m.Answer = append(m.Answer, rr)
			}
		} else {
			m.Rcode = dns.RcodeNameError
		}
		_ = w.WriteMsg(m)
	})
	server := &dns.Server{PacketConn: pc, Handler: mux}
	go func() { _ = server.ActivateAndServe() }()
	defer func() { _ = server.Shutdown() }()
	up := []netip.AddrPort{netip.MustParseAddrPort(pc.LocalAddr().String())}
	hosts, err := lookupEgressName(context.Background(), "api.example.com", up)
	if err != nil || len(hosts) != 1 || hosts[netip.MustParseAddr("93.184.216.34")] != 20*time.Second {
		t.Fatal(hosts, err)
	}
	if _, err := lookupEgressName(context.Background(), "missing.example.com", up); err == nil {
		t.Fatal("NXDOMAIN resolved")
	}
	if _, err := lookupEgressName(context.Background(), "api.example.com", nil); err == nil {
		t.Fatal("no upstream resolved")
	}
}

// Names asked under a wildcard that resolve to an address already open do
// not rewrite the table, and ended names are forgotten.
func TestEgressCacheKeepsWildcardNamesBounded(t *testing.T) {
	c, rec, now := testEgressCache(t)
	src := netip.MustParseAddr("10.20.0.5")
	if err := c.setPlans([]egressPlan{egressTestPlan(t, src.String(), netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"*.example.com"}})}); err != nil {
		t.Fatal(err)
	}
	c.Observe(src, answer(t, "a0.example.com.", "a0.example.com. 60 IN A 104.16.0.7"))
	n := len(rec.applied)
	for i := 1; i < 50; i++ {
		name := "a" + strconv.Itoa(i) + ".example.com."
		c.Observe(src, answer(t, name, name+" 30 IN A 104.16.0.7"))
	}
	if len(rec.applied) != n {
		t.Fatal("table rewritten for an address already open", len(rec.applied)-n)
	}
	if len(c.records) != 50 {
		t.Fatal(len(c.records))
	}
	*now = now.Add(2 * time.Minute)
	c.Observe(src, answer(t, "b.example.com.", "b.example.com. 60 IN A 104.16.0.8"))
	if len(c.records) != 1 || c.records["b.example.com"] == nil {
		t.Fatal("ended names kept", len(c.records))
	}
	if got := rec.hosts(src); !slices.Equal(got, []string{"104.16.0.8"}) {
		t.Fatal(got)
	}
}

// A domain denied or taken off the list closes its open hosts at once:
// the table is written again without them.
func TestEgressCacheClosesHostsOfDroppedDomains(t *testing.T) {
	src := netip.MustParseAddr("10.20.0.5")
	for name, tenant := range map[string]netpolicy.LevelRecord{
		"denied":  {Allow: []string{"*.example.com"}, Deny: []string{"bad.example.com"}},
		"removed": {Allow: []string{"good.example.com"}},
	} {
		c, rec, _ := testEgressCache(t)
		if err := c.setPlans([]egressPlan{egressTestPlan(t, src.String(), netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"*.example.com"}})}); err != nil {
			t.Fatal(err)
		}
		c.Observe(src, answer(t, "bad.example.com.", "bad.example.com. 300 IN A 104.16.0.7"))
		if got := rec.hosts(src); !slices.Equal(got, []string{"104.16.0.7"}) {
			t.Fatal(name, got)
		}
		n := len(rec.applied)
		if err := c.setPlans([]egressPlan{egressTestPlan(t, src.String(), netpolicy.LevelRecord{}, tenant)}); err != nil {
			t.Fatal(name, err)
		}
		if got := rec.hosts(src); len(rec.applied) != n+1 || len(got) != 0 {
			t.Fatal(name, "host still open", len(rec.applied)-n, got)
		}
	}
}

// A failed lookup is recorded for every app whose list names the domain,
// with the upstream asked last; a domain with no upstream to ask fails too.
func TestEgressCacheRecordsFailedLookups(t *testing.T) {
	c, _, _ := testEgressCache(t)
	type failure struct{ tenant, app, upstream, name string }
	var got []failure
	c.failed = func(src upstreamlog.Source, upstream, name, _ string) {
		got = append(got, failure{src.Tenant, src.App, upstream, name})
	}
	up := netip.MustParseAddrPort("9.9.9.9:53")
	c.lookup = func(_ context.Context, name string, ups []netip.AddrPort) (map[netip.Addr]time.Duration, error) {
		if len(ups) == 0 {
			return nil, &egressLookupError{err: errors.New("no upstream resolver")}
		}
		return nil, &egressLookupError{upstream: up, err: errors.New("SERVFAIL")}
	}
	a := egressTestPlan(t, "10.20.0.5", netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"api.example.com"}})
	a.scope = upstreamlog.Source{Tenant: "t", App: "a"}
	b := egressTestPlan(t, "10.20.0.6", netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"api.example.com"}})
	b.scope = upstreamlog.Source{Tenant: "t", App: "b"}
	lone := egressTestPlan(t, "10.20.0.7", netpolicy.LevelRecord{}, netpolicy.LevelRecord{Allow: []string{"lone.example.com"}})
	lone.scope, lone.upstreams = upstreamlog.Source{Tenant: "t", App: "c"}, nil
	if err := c.setPlans([]egressPlan{a, b, lone}); err != nil {
		t.Fatal(err)
	}
	c.resolveOnce("api.example.com")
	c.resolveOnce("lone.example.com")
	want := []failure{{"t", "a", "9.9.9.9:53", "api.example.com"}, {"t", "b", "9.9.9.9:53", "api.example.com"}, {"t", "c", "none", "lone.example.com"}}
	if !slices.Equal(got, want) {
		t.Fatal(got)
	}
}
