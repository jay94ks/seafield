// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"net/netip"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network/services"
)

func dnsAllow(add ...string) netpolicy.Change {
	return netpolicy.Change{Allow: &netpolicy.ListDelta{Add: add}}
}

func TestDNSUpstreamsBook(t *testing.T) {
	f := newBackupCore(t)
	d, err := f.p.DNSUpstreams(f.s)
	if err != nil || d.Revision != 0 || !slices.Equal(d.Global.Allow, []string{netpolicy.ServerEntry}) || d.FailureKeep != DefaultDNSFailureKeep {
		t.Fatal(d, err)
	}
	f.apply("dns-1", DNSUpstreamsAction, 0, DNSUpstreamsChange{Change: netpolicy.Change{Allow: &netpolicy.ListDelta{Add: []string{"1.1.1.1"}}, Deny: &netpolicy.ListDelta{Add: []string{"8.8.0.0/16"}}}}, state.Applied)
	before := f.s
	// A stale revision, a denied add and an empty change are refused.
	f.apply("dns-2", DNSUpstreamsAction, 0, DNSUpstreamsChange{Change: dnsAllow("9.9.9.9")}, state.ConditionFailed)
	f.apply("dns-3", DNSUpstreamsAction, 1, DNSUpstreamsChange{Change: dnsAllow("8.8.8.8")}, state.Invalid)
	f.apply("dns-4", DNSUpstreamsAction, 1, DNSUpstreamsChange{}, state.Invalid)
	f.apply("dns-5", DNSUpstreamsAction, 1, DNSUpstreamsChange{Change: netpolicy.Change{Allow: &netpolicy.ListDelta{Remove: []string{"server"}}}, FailureKeep: "72h"}, state.Applied)
	// A tenant record needs the tenant's network action, which this
	// session does not hold.
	f.apply("dns-6", DNSUpstreamsAction, 0, DNSUpstreamsChange{Tenant: "tenant", Change: dnsAllow("9.9.9.9")}, state.Forbidden)
	d, err = f.p.DNSUpstreams(f.s)
	if err != nil || d.Revision != 2 || d.Global.Revision != 2 || !slices.Equal(d.Global.Allow, []string{"1.1.1.1:53"}) || d.FailureKeep != "72h" {
		t.Fatal(d, err)
	}
	var kinds []string
	var detail eventlog.Detail
	if err := dnsUpstreamsEvents(f.p, before, f.s, func(kind, _ string, _ eventlog.Target, x eventlog.Detail) { kinds, detail = append(kinds, kind), x }); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 1 || kinds[0] != "dns-upstreams-changed" || detail.FromVersion != 1 || detail.ToVersion != 2 || detail.Reason != "-server failure-keep 72h" {
		t.Fatal(kinds, detail)
	}
	view, err := f.p.ReadDNSUpstreams(f.s, f.session, 2, DNSUpstreamsQuery{})
	if err != nil || !view.Valid() || view.Revision != 2 || !view.Editable || len(view.Effective) != 1 || view.Effective[0].Entry != "1.1.1.1:53" {
		t.Fatal(view, err)
	}
	tv, err := f.p.ReadDNSUpstreams(f.s, f.session, 2, DNSUpstreamsQuery{Tenant: "tenant"})
	if err != nil || tv.Revision != 0 || tv.Editable || len(tv.Inherited.Allow) != 1 || len(tv.Inherited.Deny) != 1 || tv.Inherited.Deny[0].From.Level != netpolicy.Cluster {
		t.Fatal(tv, err)
	}
	e, err := f.p.EffectiveDNSUpstreams(f.s, netpolicy.Scope{Tenant: "tenant", App: "app"})
	if err != nil || !slices.Equal(e.Resolve([]netip.AddrPort{netip.MustParseAddrPort("192.168.0.1:53")}), []netip.AddrPort{netip.MustParseAddrPort("1.1.1.1:53")}) {
		t.Fatal(e, err)
	}
}

func TestDNSUpstreamsApplyTenant(t *testing.T) {
	d := DNSUpstreams{Global: netpolicy.LevelRecord{Allow: []string{"server"}, Deny: []string{"8.8.0.0/16"}}, FailureKeep: DefaultDNSFailureKeep}
	next, err := d.Apply(DNSUpstreamsChange{Tenant: "t", Change: dnsAllow("9.9.9.9")}, 0)
	if err != nil || next.Revision != 1 || next.Tenants["t"].Revision != 1 || next.Global.Revision != 0 {
		t.Fatal(next, err)
	}
	if _, err := next.Apply(DNSUpstreamsChange{Tenant: "t", Change: dnsAllow("1.1.1.1")}, 0); !errors.Is(err, ErrDNSUpstreamsRevision) {
		t.Fatal(err)
	}
	var e *netpolicy.Error
	if _, err := next.Apply(DNSUpstreamsChange{Tenant: "t", Change: dnsAllow("8.8.8.8")}, 1); !errors.As(err, &e) || e.Code != netpolicy.CodeDenied {
		t.Fatal(err)
	}
	if _, err := next.Apply(DNSUpstreamsChange{Tenant: "t", Change: dnsAllow("192.168.1.1")}, 1); !errors.As(err, &e) || e.Code != netpolicy.CodePrivate {
		t.Fatal(err)
	}
	if _, err := next.Apply(DNSUpstreamsChange{Tenant: "t", FailureKeep: "1d"}, 1); err == nil {
		t.Fatal("tenant failure keep")
	}
}

func TestDNSUpstreamsTenantRecord(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = append(f.session.Scopes, access.Scope{Tenant: "tenant", Actions: []access.Action{access.ManageNetwork}})
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("dns-t1", DNSUpstreamsAction, 0, DNSUpstreamsChange{Tenant: "tenant", Change: dnsAllow("9.9.9.9")}, state.Applied)
	f.apply("dns-t2", DNSUpstreamsAction, 0, DNSUpstreamsChange{Tenant: "missing", Change: dnsAllow("9.9.9.9")}, state.Forbidden)
	tv, err := f.p.ReadDNSUpstreams(f.s, f.session, 2, DNSUpstreamsQuery{Tenant: "tenant"})
	if err != nil || tv.Revision != 1 || !tv.Editable || len(tv.Effective) != 2 || tv.Effective[1].Entry != "9.9.9.9:53" || tv.Effective[1].From.Level != netpolicy.Tenant {
		t.Fatal(tv, err)
	}
	// A tenant answer always carries its own tenant; a cluster answer
	// lists only touched tenants.
	if v, err := f.p.DNSDenyImpact(f.s, "tenant", "9.9.9.9"); err != nil || v.Apps != 0 || len(v.ByTenant) != 1 || v.ByTenant[0].Tenant != "tenant" || v.Emptied == nil {
		t.Fatal(v, err)
	}
	if v, err := f.p.DNSDenyImpact(f.s, "", "9.9.9.9"); err != nil || v.Tenants != 1 || len(v.ByTenant) != 0 {
		t.Fatal(v, err)
	}
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if writes, code := dnsUpstreamsTenantGone(f.p, f.s, c); code != state.Applied || writes != nil {
		t.Fatal(writes, code)
	}
	// A catalog without the tenant drops its record and moves the revision.
	if writes, code := dnsUpstreamsTenantGone(f.p, f.s, access.Catalog{}); code != state.Applied || len(writes) == 0 {
		t.Fatal(writes, code)
	}
	if v, err := f.p.DNSDenyImpact(f.s, "", "9.9.9.9"); err != nil || v.Tenants != 1 || v.Apps != 0 || len(v.Emptied) != 0 {
		t.Fatal(v, err)
	}
}

// A tenant deletion's write carries no operator, so it emits no
// dns-upstreams-changed event attributed to the last user change.
func TestDNSUpstreamsLastTenantGone(t *testing.T) {
	var cluster [32]byte
	if !(DNSUpstreamsLast{TenantGone: true, From: 1, To: 2}).valid(cluster, nil) {
		t.Fatal("tenant-gone last refused")
	}
	if (DNSUpstreamsLast{TenantGone: true, Origin: &UserOperation{}, From: 1, To: 2}).valid(cluster, nil) {
		t.Fatal("tenant-gone last with an operator accepted")
	}
	if (DNSUpstreamsLast{From: 1, To: 2}).valid(cluster, nil) {
		t.Fatal("user change without an operator accepted")
	}
}

// A service's compose dns: adds after its app's list for that service only;
// another service of the app and another tenant's task do not get it.
func TestDNSUpstreamLookupServiceAdditions(t *testing.T) {
	f, app := standaloneCoreFixture(t, "temp", "    dns: [9.9.9.9, 10.80.1.1]\n")
	key := services.ManagedDNSKey("tenant", "services")
	config := services.DNSConfig{Tenant: "tenant"}
	host := []netip.AddrPort{netip.MustParseAddrPort("192.0.2.53:53")}
	lookup := f.p.DNSUpstreamLookup(f.s, config, key, host)
	server := netip.MustParseAddrPort("192.0.2.53:53")
	quad9 := netip.MustParseAddrPort("9.9.9.9:53")
	if got := lookup("tenant", app, "debug"); !slices.Equal(got, []netip.AddrPort{server, quad9}) {
		t.Fatal(got)
	}
	if got := lookup("tenant", app, "other"); !slices.Equal(got, []netip.AddrPort{server}) {
		t.Fatal(got)
	}
	if got := lookup("elsewhere", app, "debug"); !slices.Equal(got, []netip.AddrPort{server}) {
		t.Fatal(got)
	}
}
