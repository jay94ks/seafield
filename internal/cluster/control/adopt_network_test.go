// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/tenancy"
)

func networkAdoption(t *testing.T, d NetworkAdoption, rev uint64) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "networks", OldID: d.Tenant + "/" + d.Name, OldRevision: rev, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func adoptedNetworkData(name string, nodes ...string) NetworkAdoption {
	d := NetworkAdoption{Tenant: "tenant", Name: name}
	for i, n := range nodes {
		// The bundle carries the old cluster's node ids.
		if old, ok := map[string]string{"node-a": oldNodeA, "node-b": oldNodeB}[n]; ok {
			n = old
		}
		d.Members = append(d.Members, NetworkAdoptionMember{Node: n, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.81." + string(rune('0'+i)) + ".0/24"), Gateway: netip.MustParseAddr("10.81." + string(rune('0'+i)) + ".1"), MTU: 1280}}})
	}
	return d
}

// adopt-network registers a TUN network with the provenance on every member:
// the new cluster fills in the owner keys and tunnel addresses, a retry of the
// same export is "already", and each refusal names the item and the rule.
func TestAdoptNetwork(t *testing.T) {
	f, _ := newClusterNodes(t, 2)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
	tunNetwork(t, f, "plain", []string{"node-a"})
	d := adoptedNetworkData("shared", "node-a", "node-b")
	a := networkAdoption(t, d, 9)
	f.apply("adopt-net", AdoptNetworkAction, 0, a, state.Applied)
	r, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	members := 0
	for _, v := range r.Networks.AllNetworks() {
		if v.Logical != "shared" {
			continue
		}
		members++
		if v.Adopted == nil || v.Adopted.ExportDigest != a.Digest || v.Adopted.OldID != "tenant/shared" || v.Adopted.OldRevision != 9 || v.Owner == ([32]byte{}) || len(v.TunnelAddresses) != 1 {
			t.Fatalf("adopted member: %+v", v)
		}
	}
	if members != 2 {
		t.Fatal("members:", members)
	}
	items, err := f.p.Adopted(f.s, "networks")
	if err != nil || len(items) != 1 || items["tenant/shared"] != (AdoptedItem{Digest: a.Digest, NewID: "tenant/shared"}) {
		t.Fatalf("adopted networks: %v %v", items, err)
	}
	f.apply("adopt-net-again", AdoptNetworkAction, 0, a, state.NotMet)
	if _, res := f.try("admin", AdoptNetworkAction, 0, a); !strings.Contains(res.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", res.Code, res.Reason)
	}
	// Other content under the name, a tenant that is not adopted, a node that
	// has not joined, and a network created the ordinary way all refuse by name.
	other := adoptedNetworkData("shared", "node-a")
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, other, 9)); res.Code != state.NotMet || !strings.Contains(res.Reason, "already exists") {
		t.Fatalf("other content under the name: %v %q", res.Code, res.Reason)
	}
	ghost := adoptedNetworkData("lan", "node-a")
	ghost.Tenant = "ghost"
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, ghost, 1)); res.Code != state.NotMet || !strings.Contains(res.Reason, "tenant ghost") {
		t.Fatalf("a tenant not adopted: %v %q", res.Code, res.Reason)
	}
	away := adoptedNetworkData("lan", "node-z")
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, away, 1)); res.Code != state.NotMet || !strings.Contains(res.Reason, "node node-z") {
		t.Fatalf("a node that has not joined: %v %q", res.Code, res.Reason)
	}
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, adoptedNetworkData("plain", "node-a"), 1)); res.Code != state.NotMet || !strings.Contains(res.Reason, "already exists") {
		t.Fatalf("a network made the ordinary way: %v %q", res.Code, res.Reason)
	}
	// Overlapping pools belong to the new cluster's rules, not to the export.
	clash := adoptedNetworkData("clash", "node-a")
	clash.Members[0].Pools[0].Prefix = netip.MustParsePrefix("10.81.0.0/24")
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, clash, 1)); res.Code != state.NotMet || !strings.Contains(res.Reason, "network rules") {
		t.Fatalf("overlapping pools: %v %q", res.Code, res.Reason)
	}
	// Only the system administrator re-registers.
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, adoptedNetworkData("late", "node-a"), 1)); res.Code == state.Applied {
		t.Fatal("a network manager adopted a network")
	}
}

// A second export taken right before the old cluster stops replaces what the
// ordinary actions change in place (toggles, packet queue) on every member,
// and nothing a person changed here; a pool, a member or the whole network
// gone are not changed in place and stop by name.
func TestAdoptNetworkSecondImport(t *testing.T) {
	f, _ := newClusterNodes(t, 2)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
	first := networkAdoption(t, adoptedNetworkData("shared", "node-a", "node-b"), 9)
	f.apply("first", AdoptNetworkAction, 0, first, state.Applied)
	members := func() []tenancy.Network {
		t.Helper()
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		var out []tenancy.Network
		for _, v := range r.Networks.AllNetworks() {
			if v.Logical == "shared" {
				out = append(out, v)
			}
		}
		if len(out) != 2 {
			t.Fatalf("members = %d", len(out))
		}
		return out
	}
	later := func(d NetworkAdoption, rev uint64, replaces string) exportbundle.Adoption {
		a := networkAdoption(t, d, rev)
		a.Replaces = replaces
		return a
	}
	refused := func(a exportbundle.Adoption, want string) {
		t.Helper()
		if _, r := f.try("admin", AdoptNetworkAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("code %v reason %q (want %q)", r.Code, r.Reason, want)
		}
	}

	changed := adoptedNetworkData("shared", "node-a", "node-b")
	changed.Toggles = []tenancy.NetworkToggle{tenancy.ToggleBridgeInbound}
	changed.PacketQueue = &tenancy.PacketQueue{Packets: 2, Bytes: 4096}
	second := later(changed, 10, first.Digest)
	f.apply("second", AdoptNetworkAction, 0, second, state.Applied)
	for _, v := range members() {
		if !slices.Equal(v.Toggles, changed.Toggles) || v.PacketQueue == nil || *v.PacketQueue != *changed.PacketQueue ||
			v.Adopted == nil || v.Adopted.ExportDigest != second.Digest || v.Adopted.OldRevision != 10 || v.Left == nil || v.Left.Revision != v.Revision {
			t.Fatalf("after the replacement: %+v %+v", v, v.Adopted)
		}
	}
	if items, _ := f.p.Adopted(f.s, "networks"); items["tenant/shared"] != (AdoptedItem{Digest: second.Digest, NewID: "tenant/shared"}) {
		t.Fatalf("adopted networks: %v", items)
	}
	refused(second, "already adopted")
	refused(later(changed, 8, second.Digest), "older than")
	refused(later(changed, 11, first.Digest), "does not replace")

	// A pool, a member and the whole network are not changed in place.
	pools := adoptedNetworkData("shared", "node-a", "node-b")
	pools.Members[0].Pools[0].MTU = 1300
	refused(later(pools, 11, second.Digest), "not changed in place")
	refused(later(adoptedNetworkData("shared", "node-a"), 11, second.Digest), "not changed in place")
	gone := exportbundle.Adoption{Kind: "networks", OldID: "tenant/shared", OldRevision: 11, BundleID: "bundle-1", Replaces: second.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	refused(gone, "does not remove a network")
	for _, v := range members() {
		if v.Adopted.ExportDigest != second.Digest {
			t.Fatalf("a refused item changed the network: %+v", v.Adopted)
		}
	}

	// A person turns a toggle off here: the next export does not overwrite it.
	r, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("person", "set-network-toggle", r.Networks.Revision(), NetworkToggleSet{Tenant: "tenant", Name: "shared", Toggle: tenancy.ToggleBridgeInbound, On: false}, state.Applied)
	third := adoptedNetworkData("shared", "node-a", "node-b")
	refused(later(third, 12, second.Digest), "changed in this cluster")
}

// The Bridge of a tenant network registered from an export takes over the old
// cluster's network of the same key, with the old node's id. A network made
// here and the system network take nothing over.
func TestAdoptedNetworkBridgeTakesOverTheOldOne(t *testing.T) {
	f, _ := newClusterNodes(t, 2)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
	tunNetwork(t, f, "plain", []string{"node-a"})
	f.apply("adopt-net", AdoptNetworkAction, 0, networkAdoption(t, adoptedNetworkData("shared", "node-a", "node-b"), 9), state.Applied)
	bridge := func(tenant, name, node string) string {
		return tenancy.SourceIdentity{Kind: "bridge", Tenant: tenant, Network: name, Node: node}.Key()
	}
	old, owners, ok, err := f.p.OldBridge(f.s, bridge("tenant", "shared", "node-a"))
	if err != nil || !ok || old != bridge("tenant", "shared", oldNodeA) || len(owners) != 1 {
		t.Fatal(old, owners, ok, err)
	}
	for _, key := range []string{
		bridge("tenant", "plain", "node-a"),
		bridge("", tenancy.SystemNetwork, "node-a"),
		tenancy.SourceIdentity{Kind: "tun", Tenant: "tenant", Network: "shared", Node: "node-a"}.Key(),
	} {
		if _, _, ok, err := f.p.OldBridge(f.s, key); ok || err != nil {
			t.Fatal(key, ok, err)
		}
	}
}

// setStandbyPhase writes the cluster's standby record as the initialization
// and the switch would, without the signed reports of the nodes.
func (f *backupCoreFixture) setStandbyPhase(phase string) {
	f.t.Helper()
	raw, err := json.Marshal(StandbyRecord{Schema: 1, Cluster: f.p.Cluster, Phase: phase})
	if err != nil {
		f.t.Fatal(err)
	}
	f.s, _, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: 1, RequestID: "standby-" + phase, Key: StandbyKey, Value: phase}, f.p.Validate, func(state.State, state.Command) (map[string][]byte, state.Code) {
		return map[string][]byte{StandbyKey: raw}, state.Applied
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// While the cluster waits no node has made anything for an adopted network, so
// a changed export replaces it whole (a pool, a member) and a network that is
// gone is taken away, with its native source rows; the same stops as for the
// in-place replacement hold (a person's change, an older export), and once the
// cluster has switched the whole replacement is refused as before.
func TestAdoptNetworkIsReplacedWholeOnlyWhileTheClusterWaits(t *testing.T) {
	f, _ := newClusterNodes(t, 2)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
	first := networkAdoption(t, adoptedNetworkData("shared", "node-a", "node-b"), 9)
	f.apply("first", AdoptNetworkAction, 0, first, state.Applied)
	f.setStandbyPhase(StandbyWaiting)
	members := func() []tenancy.Network {
		t.Helper()
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		var out []tenancy.Network
		for _, v := range r.Networks.AllNetworks() {
			if v.Logical == "shared" {
				out = append(out, v)
			}
		}
		return out
	}
	rows := func() int {
		n := 0
		for k := range f.s.Objects("") {
			if strings.Contains(k, "shared") && f.s.Object(k).Present && !strings.HasPrefix(k, ResourcesKey) {
				n++
			}
		}
		return n
	}
	later := func(d NetworkAdoption, rev uint64, replaces string) exportbundle.Adoption {
		a := networkAdoption(t, d, rev)
		a.Replaces = replaces
		return a
	}
	refused := func(a exportbundle.Adoption, want string) {
		t.Helper()
		if _, r := f.try("admin", AdoptNetworkAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("code %v reason %q (want %q)", r.Code, r.Reason, want)
		}
	}
	both := rows()
	if both == 0 || len(members()) != 2 {
		t.Fatalf("the first adoption left %d rows, %d members", both, len(members()))
	}

	// A pool that differs: the whole network is replaced, the rows follow.
	pools := adoptedNetworkData("shared", "node-a", "node-b")
	for i := range pools.Members {
		pools.Members[i].Pools[0].MTU = 1300
	}
	second := later(pools, 10, first.Digest)
	f.apply("second", AdoptNetworkAction, 0, second, state.Applied)
	ms := members()
	if len(ms) != 2 || rows() != both {
		t.Fatalf("after the pool changed: %d members, %d rows (was %d)", len(ms), rows(), both)
	}
	for _, v := range ms {
		if v.Adopted == nil || v.Adopted.ExportDigest != second.Digest || v.Left == nil {
			t.Fatalf("provenance after the whole replacement: %+v", v.Adopted)
		}
	}
	// A member that is gone from the export: its rows go with it.
	third := later(adoptedNetworkData("shared", "node-a"), 11, second.Digest)
	f.apply("third", AdoptNetworkAction, 0, third, state.Applied)
	if len(members()) != 1 || rows() >= both {
		t.Fatalf("after a member went: %d members, %d rows (was %d)", len(members()), rows(), both)
	}
	// A person changes it here: the next export is stopped, by name.
	r, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("person", "set-network-toggle", r.Networks.Revision(), NetworkToggleSet{Tenant: "tenant", Name: "shared", Toggle: tenancy.ToggleBridgeInbound, On: true}, state.Applied)
	refused(later(adoptedNetworkData("shared", "node-a", "node-b"), 12, third.Digest), "changed in this cluster")
	gone := exportbundle.Adoption{Kind: "networks", OldID: "tenant/shared", OldRevision: 12, BundleID: "bundle-1", Replaces: third.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	refused(gone, "changed in this cluster")
	if len(members()) != 1 {
		t.Fatal("a refused item changed the network")
	}
}

// A network that is gone from the export is taken away, native rows included,
// while the cluster waits; once it has switched the same removal is refused.
func TestAdoptNetworkGoneIsTakenAwayOnlyWhileTheClusterWaits(t *testing.T) {
	for _, phase := range []string{StandbyWaiting, StandbySwitched} {
		f, _ := newClusterNodes(t, 2)
		f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
		f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
		first := networkAdoption(t, adoptedNetworkData("shared", "node-a", "node-b"), 9)
		f.apply("first", AdoptNetworkAction, 0, first, state.Applied)
		f.setStandbyPhase(phase)
		gone := exportbundle.Adoption{Kind: "networks", OldID: "tenant/shared", OldRevision: 10, BundleID: "bundle-1", Replaces: first.Digest}
		gone.Digest = exportbundle.AdoptionDigest(gone)
		if phase == StandbySwitched {
			if _, r := f.try("admin", AdoptNetworkAction, 0, gone); r.Code != state.NotMet || !strings.Contains(r.Reason, "switched out of standby") {
				t.Fatalf("after the switch: %v %q", r.Code, r.Reason)
			}
			continue
		}
		f.apply("gone", AdoptNetworkAction, 0, gone, state.Applied)
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range r.Networks.AllNetworks() {
			if v.Logical == "shared" {
				t.Fatalf("a member is left: %+v", v)
			}
		}
		for k, o := range f.s.Objects("") {
			if o.Present && strings.Contains(k, "shared") && !strings.HasPrefix(k, ResourcesKey) {
				t.Fatalf("a native source row is left: %s", k)
			}
		}
		if items, _ := f.p.Adopted(f.s, "networks"); len(items) != 0 {
			t.Fatalf("adopted networks: %v", items)
		}
		// The same removal again: nothing is adopted any more.
		if _, res := f.try("admin", AdoptNetworkAction, 0, gone); res.Code != state.NotMet {
			t.Fatalf("a removal of what is gone: %v %q", res.Code, res.Reason)
		}
	}
}

// A goal that holds a reference to the network stops its removal; one that is
// draining, of another tenant or of another network does not.
func TestAnAppGoalAttachedToTheNetworkIsFound(t *testing.T) {
	goal := func(tenant, network string, drain bool) deployment.GoalResources {
		raw, _ := json.Marshal(deployment.NetworkReference{Tenant: tenant, Network: network})
		g := deployment.GoalCommand{Kind: "network-ref", Config: raw}
		if drain {
			g.Lifecycle = &schema.Lifecycle{Drain: true}
		}
		return deployment.GoalResources{Goal: g}
	}
	ids := map[string]bool{"shared": true, "net-1": true}
	goals := map[string]deployment.GoalResources{
		"draining": goal("tenant", "net-1", true), "other-tenant": goal("other", "net-1", false), "other-network": goal("tenant", "net-2", false),
	}
	if key, ok := attachedGoal(goals, "tenant", ids, "shared"); ok {
		t.Fatalf("found %s", key)
	}
	goals["app"] = goal("tenant", "net-1", false)
	if key, ok := attachedGoal(goals, "tenant", ids, "shared"); !ok || key != "app" {
		t.Fatalf("found %q %v", key, ok)
	}
}
