// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
)

func dnsAdoption(t *testing.T, network string, policy services.ManagedDNSPolicy, rev uint64, replaces string) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(NetworkDNSAdoption{Tenant: "tenant", Network: network, Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "network-dns", OldID: "tenant/" + network, OldRevision: rev, BundleID: "bundle-1", Replaces: replaces, Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func dnsRemoval(network string, rev uint64, replaces string) exportbundle.Adoption {
	a := exportbundle.Adoption{Kind: "network-dns", OldID: "tenant/" + network, OldRevision: rev, BundleID: "bundle-2", Replaces: replaces}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func quietDNSPolicy(ttl uint32) services.ManagedDNSPolicy {
	return services.ManagedDNSPolicy{Enabled: true, Zone: "apps.sfc.test.", TTL: ttl, NegativeTTL: 5, Transports: []string{"udp", "tcp"}, Upstreams: []netip.AddrPort{}, MaxQueries: 8, MaxCacheEntries: 8, MaxResponseBytes: 4096, MaxConnections: 4, RequestTimeoutMS: 1000}
}

// twoNodeNetwork makes a TUN network of the tenant on both nodes of the
// managed DNS fixture; n picks its pools.
func twoNodeNetwork(t *testing.T, f *backupCoreFixture, name string, n int) {
	t.Helper()
	network := tenancy.TUNDefinition{Tenant: "tenant", Name: name, Members: []tenancy.TUNNode{
		{Node: "node-a", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.8%d.1.0/24", n)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.8%d.1.1", n)), MTU: 1280}}},
		{Node: "node-b", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.8%d.2.0/24", n)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.8%d.2.1", n)), MTU: 1280}}},
	}}
	r, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	managedDNSChange(t, f, "net-"+name, "create-tun-network", r.Networks.Revision(), network, state.Applied)
}

func adoptRefusal(t *testing.T, f *backupCoreFixture, id string, a exportbundle.Adoption, want string) {
	t.Helper()
	if _, res := f.try("admin", AdoptNetworkDNSAction, 0, a); res.Code != state.NotMet || !strings.Contains(res.Reason, want) {
		t.Fatalf("%s: %v %q, want a refusal naming %q", id, res.Code, res.Reason, want)
	}
}

// adopt-network-dns registers the DNS policy of a network with its provenance;
// the same export again is "already"; a second import replaces it only when it
// names the digest it replaces, is not older, and nobody changed the policy
// here; an empty item takes the adoption back by disabling the policy; and a
// policy somebody set here is never taken over.
func TestAdoptNetworkDNSSecondImport(t *testing.T) {
	f, _, _ := managedDNSProjectionFixture(t)
	twoNodeNetwork(t, f, "plain", 1)
	key := services.ManagedDNSKey("tenant", "plain")

	first := dnsAdoption(t, "plain", quietDNSPolicy(10), 5, "")
	f.apply("dns-1", AdoptNetworkDNSAction, 0, first, state.Applied)
	source := func() ManagedDNSSource {
		t.Helper()
		all, err := f.p.ManagedDNS(f.s)
		if err != nil || !f.s.Object(key).Present {
			t.Fatal("no DNS policy", err)
		}
		return all[key]
	}
	if got := source(); got.Adopted == nil || got.Adopted.ExportDigest != first.Digest || got.Adopted.OldID != "tenant/plain" || got.Definition.Policy.TTL != 10 {
		t.Fatalf("adopted policy: %+v", got)
	}
	items, err := f.p.Adopted(f.s, "network-dns")
	if err != nil || items["tenant/plain"] != (AdoptedItem{Digest: first.Digest, NewID: "tenant/plain"}) {
		t.Fatalf("adopted list: %v %v", items, err)
	}
	if _, res := f.try("admin", AdoptNetworkDNSAction, 0, first); res.Code != state.NotMet || !strings.Contains(res.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", res.Code, res.Reason)
	}

	// Another digest has to name the one it replaces, and not be older.
	second := dnsAdoption(t, "plain", quietDNSPolicy(20), 6, first.Digest)
	adoptRefusal(t, f, "no replaces", dnsAdoption(t, "plain", quietDNSPolicy(20), 6, ""), "does not replace")
	adoptRefusal(t, f, "other replaces", dnsAdoption(t, "plain", quietDNSPolicy(20), 6, "other"), "does not replace")
	adoptRefusal(t, f, "older", dnsAdoption(t, "plain", quietDNSPolicy(20), 4, first.Digest), "older")
	f.apply("dns-2", AdoptNetworkDNSAction, 0, second, state.Applied)
	if got := source(); got.Adopted == nil || got.Adopted.ExportDigest != second.Digest || got.Definition.Policy.TTL != 20 {
		t.Fatalf("replaced policy: %+v", got)
	}

	// An administrator changes it here: neither a replacement nor a removal
	// takes it back from them.
	changed := source().Definition
	changed.Policy.TTL = 99
	managedDNSChange(t, f, "admin-dns", "configure-network-dns", f.s.Object(key).Revision, changed, state.Applied)
	adoptRefusal(t, f, "changed", dnsAdoption(t, "plain", quietDNSPolicy(30), 7, second.Digest), "changed in this cluster")
	adoptRefusal(t, f, "changed removal", dnsRemoval("plain", 7, second.Digest), "changed in this cluster")

	// A policy somebody set here and an item that was never adopted.
	adoptRefusal(t, f, "set here", dnsAdoption(t, "plain", quietDNSPolicy(30), 1, ""), "already has a DNS policy")
	adoptRefusal(t, f, "removal of nothing", dnsRemoval("nowhere", 1, first.Digest), "not adopted")

	// An item gone from the new bundle takes its adoption back: disabled, and
	// again refused once it is gone.
	twoNodeNetwork(t, f, "lan", 2)
	lan := dnsAdoption(t, "lan", quietDNSPolicy(10), 3, "")
	f.apply("dns-lan", AdoptNetworkDNSAction, 0, lan, state.Applied)
	adoptRefusal(t, f, "stale removal", dnsRemoval("lan", 3, "other"), "does not replace")
	f.apply("dns-lan-gone", AdoptNetworkDNSAction, 0, dnsRemoval("lan", 3, lan.Digest), state.Applied)
	if all, err := f.p.ManagedDNS(f.s); err != nil || all[services.ManagedDNSKey("tenant", "lan")].Adopted == nil {
		t.Fatal("the removal lost the provenance", err)
	}
}

// reducerTarget is the importer's Target over the real reducer: every request
// the importer builds is signed and applied as a user operation would be.
type reducerTarget struct {
	t *testing.T
	f *backupCoreFixture
	n int
	// nodesElsewhere says the nodes were registered by the test itself, not by
	// the bundle under test: the target does not list them.
	nodesElsewhere bool
}

func (r *reducerTarget) Adopted(_ context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	if kind == "nodes" && r.nodesElsewhere {
		return map[string]exportbundle.Adopted{}, nil
	}
	items, err := r.f.p.Adopted(r.f.s, kind)
	if err != nil {
		return nil, err
	}
	out := map[string]exportbundle.Adopted{}
	for id, it := range items {
		out[id] = exportbundle.Adopted{Digest: it.Digest, NewID: it.NewID}
	}
	return out, nil
}

func (r *reducerTarget) CanReplace(kind string) bool {
	return kind == "network-dns" || kind == "dns-records" || kind == "dns-upstreams" || kind == "egress" || kind == "cluster-firewall" || kind == "quotas"
}

func (r *reducerTarget) Adopt(_ context.Context, a exportbundle.Adoption) (string, error) {
	r.t.Helper()
	action, ok := map[string]string{"network-dns": AdoptNetworkDNSAction, "dns-records": AdoptDNSRecordsAction, "dns-upstreams": AdoptDNSUpstreamsAction, "egress": AdoptEgressAction, "cluster-firewall": AdoptClusterFirewallAction, "quotas": AdoptQuotaAction}[a.Kind]
	if !ok {
		return "", fmt.Errorf("no action for %s", a.Kind)
	}
	_, res := r.f.try("admin", action, 0, a)
	switch {
	case res.Code == state.Applied:
		r.n++
		r.f.apply(fmt.Sprintf("import-%d", r.n), action, 0, a, state.Applied)
	case res.Code == state.NotMet && strings.Contains(res.Reason, "already adopted"):
	default:
		return "", fmt.Errorf("%v: %s", res.Code, res.Reason)
	}
	return a.OldID, nil
}

func dnsBundle(t *testing.T, id string, items map[string][2]any) exportbundle.Bundle {
	t.Helper()
	b := exportbundle.Bundle{ID: id}
	for network, v := range items {
		data, err := json.Marshal(NetworkDNSAdoption{Tenant: "tenant", Network: network, Policy: v[0].(services.ManagedDNSPolicy)})
		if err != nil {
			t.Fatal(err)
		}
		b.Items = append(b.Items, exportbundle.Item{Kind: "network-dns", OldID: "tenant/" + network, OldRevision: v[1].(uint64), Data: data})
	}
	return b
}

func stepsOf(steps []exportbundle.Step) string {
	var out []string
	for _, s := range steps {
		out = append(out, s.Action+" "+s.OldID)
	}
	return strings.Join(out, ", ")
}

// A second export taken right before the old cluster stops, through the real
// importer: a changed item is replaced, an item that left is taken back (the
// importer sends no revision for it), a repeated bundle has nothing to do, and
// an item that comes back is a first adoption again unless somebody changed the
// policy here in between.
func TestNetworkDNSSecondExportThroughTheImporter(t *testing.T) {
	f, _, _ := managedDNSProjectionFixture(t)
	twoNodeNetwork(t, f, "plain", 1)
	ctx := context.Background()
	tg := &reducerTarget{t: t, f: f}
	run := func(b exportbundle.Bundle) string {
		t.Helper()
		steps, err := exportbundle.Import(ctx, tg, b)
		if err != nil {
			t.Fatalf("import %s: %v (%s)", b.ID, err, stepsOf(steps))
		}
		return stepsOf(steps)
	}
	item := func(ttl uint32, rev uint64) map[string][2]any {
		return map[string][2]any{"plain": {quietDNSPolicy(ttl), rev}}
	}
	if got := run(dnsBundle(t, "b1", item(10, 5))); got != "adopt tenant/plain" {
		t.Fatalf("first: %s", got)
	}
	if got := run(dnsBundle(t, "b1", item(10, 5))); got != "skip tenant/plain" {
		t.Fatalf("same again: %s", got)
	}
	if got := run(dnsBundle(t, "b2", item(20, 6))); got != "replace tenant/plain" {
		t.Fatalf("changed: %s", got)
	}
	key := services.ManagedDNSKey("tenant", "plain")
	policy := func() services.ManagedDNSPolicy {
		t.Helper()
		all, err := f.p.ManagedDNS(f.s)
		if err != nil {
			t.Fatal(err)
		}
		return all[key].Definition.Policy
	}
	if p := policy(); !p.Enabled || p.TTL != 20 {
		t.Fatalf("after the replacement: %+v", p)
	}
	if got := run(dnsBundle(t, "b3", nil)); got != "remove tenant/plain" {
		t.Fatalf("left the export: %s", got)
	}
	if p := policy(); p.Enabled {
		t.Fatal("the removal left the policy enabled")
	}
	if items, _ := f.p.Adopted(f.s, "network-dns"); len(items) != 0 {
		t.Fatalf("a taken-back policy is still listed: %v", items)
	}
	if got := run(dnsBundle(t, "b3", nil)); got != "" {
		t.Fatalf("a repeated removal has steps: %s", got)
	}
	if got := run(dnsBundle(t, "b2", item(20, 6))); got != "adopt tenant/plain" {
		t.Fatalf("an item that comes back: %s", got)
	}
	if p := policy(); !p.Enabled || p.TTL != 20 {
		t.Fatalf("after it came back: %+v", p)
	}

	// The same again, but somebody changes the policy here while it is gone.
	run(dnsBundle(t, "b4", nil))
	all, err := f.p.ManagedDNS(f.s)
	if err != nil {
		t.Fatal(err)
	}
	changed := all[key].Definition
	changed.Policy.TTL = 99
	managedDNSChange(t, f, "admin-dns-2", "configure-network-dns", f.s.Object(key).Revision, changed, state.Applied)
	if _, err := exportbundle.Import(ctx, tg, dnsBundle(t, "b2", item(20, 6))); err == nil || !strings.Contains(err.Error(), "already has a DNS policy") {
		t.Fatalf("an item over a policy changed here: %v", err)
	}
}
