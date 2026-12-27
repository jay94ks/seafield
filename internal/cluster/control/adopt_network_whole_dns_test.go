// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// wholeDNSFixture is a waiting cluster that holds an adopted network of two
// members with an adopted, enabled DNS policy: how nearly every production
// network looks.
func wholeDNSFixture(t *testing.T) (f *backupCoreFixture, first, dns exportbundle.Adoption) {
	t.Helper()
	f, _ = newClusterNodes(t, 2)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
	first = networkAdoption(t, adoptedNetworkData("shared", "node-a", "node-b"), 9)
	f.apply("first", AdoptNetworkAction, 0, first, state.Applied)
	dns = dnsAdoption(t, "shared", quietDNSPolicy(10), 5, "")
	f.apply("dns-1", AdoptNetworkDNSAction, 0, dns, state.Applied)
	f.setStandbyPhase(StandbyWaiting)
	return f, first, dns
}

// projectionsWork reads the two projections the nodes act on and returns the
// members of the network and its DNS policy.
func projectionsWork(t *testing.T, f *backupCoreFixture) (members []tenancy.Network, dns services.ManagedDNSPolicy, hasDNS bool) {
	t.Helper()
	r, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal("resource projection:", err)
	}
	if _, err = f.p.ProjectResources(f.s); err != nil {
		t.Fatal("resource projection of the nodes:", err)
	}
	all, err := f.p.ManagedDNS(f.s)
	if err != nil {
		t.Fatal("DNS projection:", err)
	}
	for _, v := range r.Networks.AllNetworks() {
		if v.Logical == "shared" {
			members = append(members, v)
		}
	}
	src, ok := all[services.ManagedDNSKey("tenant", "shared")]
	return members, src.Definition.Policy, ok
}

// A network that carries an enabled DNS policy is replaced whole while the
// cluster waits: the projections keep working, the policy stays on the members
// that stay, and an export that no longer has the network takes the policy
// away first (the ordinary network change refuses while it is enabled).
func TestAdoptNetworkWholeKeepsItsDNSPolicy(t *testing.T) {
	f, first, dns := wholeDNSFixture(t)
	if ms, p, ok := projectionsWork(t, f); len(ms) != 2 || !ok || !p.Enabled {
		t.Fatalf("before: %d members, policy %v %+v", len(ms), ok, p)
	}

	// A pool changes and a member is gone.
	changed := adoptedNetworkData("shared", "node-a")
	changed.Members[0].Pools[0].MTU = 1300
	second := networkAdoption(t, changed, 10)
	second.Replaces = first.Digest
	f.apply("second", AdoptNetworkAction, 0, second, state.Applied)
	ms, p, ok := projectionsWork(t, f)
	if len(ms) != 1 || ms[0].Node != "node-a" {
		t.Fatalf("members after the replacement: %+v", ms)
	}
	if !ok || !p.Enabled || p.TTL != 10 {
		t.Fatalf("the DNS policy after the replacement: %v %+v", ok, p)
	}
	for k, o := range f.s.Objects("") {
		if o.Present && strings.Contains(k, "shared") && strings.Contains(string(o.Value), "node-b") && !strings.HasPrefix(k, ResourcesKey) && !strings.Contains(k, "dns") {
			t.Fatalf("a row still names the member that is gone: %s", k)
		}
	}

	// The network is gone from the export: the DNS item first, then the network.
	gone := exportbundle.Adoption{Kind: "networks", OldID: "tenant/shared", OldRevision: 11, BundleID: "bundle-2", Replaces: second.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	f.apply("dns-gone", AdoptNetworkDNSAction, 0, dnsRemoval("shared", 6, dns.Digest), state.Applied)
	f.apply("gone", AdoptNetworkAction, 0, gone, state.Applied)
	if ms, _, _ := projectionsWork(t, f); len(ms) != 0 {
		t.Fatalf("members left: %+v", ms)
	}

	// A later export has the network again: it is adopted, and its DNS with it.
	back := networkAdoption(t, adoptedNetworkData("shared", "node-a", "node-b"), 12)
	f.apply("back", AdoptNetworkAction, 0, back, state.Applied)
	again := dnsAdoption(t, "shared", quietDNSPolicy(10), 7, "")
	f.apply("dns-again", AdoptNetworkDNSAction, 0, again, state.Applied)
	if ms, p, ok := projectionsWork(t, f); len(ms) != 2 || !ok || !p.Enabled {
		t.Fatalf("after the network came back: %d members, policy %v %+v", len(ms), ok, p)
	}
}

// With the policy still enabled the network cannot be taken away; the stop
// names the policy, so the DNS item has to come first.
func TestAdoptNetworkGoneWhileItsDNSPolicyIsOn(t *testing.T) {
	f, first, _ := wholeDNSFixture(t)
	gone := exportbundle.Adoption{Kind: "networks", OldID: "tenant/shared", OldRevision: 10, BundleID: "bundle-2", Replaces: first.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	_, r := f.try("admin", AdoptNetworkAction, 0, gone)
	if r.Code != state.NotMet || !strings.Contains(r.Reason, "DNS") {
		t.Fatalf("code %v reason %q (want a stop that names the DNS policy)", r.Code, r.Reason)
	}
	if ms, _, ok := projectionsWork(t, f); len(ms) != 2 || !ok {
		t.Fatal("a refused removal changed the network")
	}
}
