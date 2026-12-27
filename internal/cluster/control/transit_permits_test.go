// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func transitPermitFixture(t *testing.T) *backupCoreFixture {
	t.Helper()
	f, _ := newClusterNodes(t, 3)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.features = true
	return f
}

// A relay carries the pairs among the members named in its permit and no
// other pair; a replaced permit replaces, a revoked one is gone.
func TestTransitPermitGrantCarriesOnlyThePermittedPairs(t *testing.T) {
	f := transitPermitFixture(t)
	all := func(string) bool { return true }
	f.apply("tp-1", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: []string{"node-b", "node-a"}, Rate: 1_000_000, Control: true}, state.Applied)
	b, err := f.p.TransitPermits(f.s)
	if err != nil || b.Revision != 1 || len(b.Permits) != 1 || !slices.Equal(b.Permits[0].Members, []string{"node-a", "node-b"}) {
		t.Fatal(b, err)
	}
	if !b.Carries("node-c", "node-a", "node-b", all) || !b.Carries("node-c", "node-b", "node-a", all) {
		t.Fatal("the permitted pair is not carried")
	}
	// Another relay, a pair with the relay itself and a pair of one are not.
	if b.Carries("node-a", "node-b", "node-c", all) || b.Carries("node-c", "node-a", "node-c", all) || b.Carries("node-c", "node-a", "node-a", all) || b.Carries("node-c", "node-a", "node-x", all) {
		t.Fatal("a pair outside the permit is carried")
	}
	// A removed node stops counting without any write.
	if b.Carries("node-c", "node-a", "node-b", func(n string) bool { return n != "node-b" }) || b.Carries("node-c", "node-a", "node-b", func(n string) bool { return n != "node-c" }) {
		t.Fatal("a gone node still counts")
	}
	if got := b.RelaysFor("node-a", "node-b", all); !slices.Equal(got, []string{"node-c"}) {
		t.Fatal(got)
	}
	// A grant to the same relay replaces the entry.
	f.apply("tp-2", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-b", "node-x"}, Rate: 1_000_000, Control: true}, state.NotMet)
	f.apply("tp-3", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-a", Members: []string{"node-b", "node-c"}, Rate: 1_000_000, Control: true}, state.Applied)
	if b, err = f.p.TransitPermits(f.s); err != nil || len(b.Permits) != 2 || b.Permits[0].Relay != "node-a" {
		t.Fatal(b, err)
	}
	f.apply("tp-4", RevokeTransitPermitAction, 2, TransitPermitRevoke{Relay: "node-c"}, state.Applied)
	if b, err = f.p.TransitPermits(f.s); err != nil || len(b.Permits) != 1 || b.Carries("node-c", "node-a", "node-b", all) {
		t.Fatal(b, err)
	}
}

func TestTransitPermitRefusals(t *testing.T) {
	f := transitPermitFixture(t)
	f.apply("tr-1", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-b"}, Rate: 1_000_000, Control: true}, state.Applied)
	// Stale revision, a relay listing itself, one member, a duplicate, an
	// unknown node and a malformed payload are each refused.
	f.apply("tr-2", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-a", Members: []string{"node-b", "node-c"}, Rate: 1_000_000, Control: true}, state.ConditionFailed)
	f.apply("tr-3", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-c"}, Rate: 1_000_000, Control: true}, state.NotMet)
	f.apply("tr-4", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a"}, Rate: 1_000_000, Control: true}, state.NotMet)
	f.apply("tr-5", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-a"}, Rate: 1_000_000, Control: true}, state.NotMet)
	f.apply("tr-6", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-zz", Members: []string{"node-a", "node-b"}, Rate: 1_000_000, Control: true}, state.NotMet)
	f.apply("tr-7", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "", Members: nil, Rate: 1_000_000, Control: true}, state.Invalid)
	f.apply("tr-8", RevokeTransitPermitAction, 1, TransitPermitRevoke{Relay: "node-a"}, state.NotMet)
	if b, err := f.p.TransitPermits(f.s); err != nil || b.Revision != 1 || len(b.Permits) != 1 {
		t.Fatal(b, err)
	}
}

func TestTransitPermitNeedsAClusterManager(t *testing.T) {
	f := transitPermitFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("tm-1", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-b"}, Rate: 1_000_000, Control: true}, state.Forbidden)
}

// A permit's cap is required and checked: no default, nothing above the most
// a permit may carry, a flow limit inside the relay's table, and something to
// carry. The accepted entry keeps what was granted.
func TestTransitPermitRateFlowsAndWhatItCarries(t *testing.T) {
	f := transitPermitFixture(t)
	m := []string{"node-a", "node-b"}
	f.apply("tc-1", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: m, Control: true}, state.NotMet)                           // no rate
	f.apply("tc-2", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: m, Control: true, Rate: MaxTransitRate + 1}, state.NotMet) // too fast
	f.apply("tc-3", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: m, Control: true, Rate: 1000, Flows: MaxTransitFlowLimit + 1}, state.NotMet)
	f.apply("tc-4", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: m, Rate: 1000}, state.NotMet)                                   // carries nothing
	f.apply("tc-5", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: m, Rate: 1000, Networks: []string{"team"}}, state.NotMet)       // not tenant/name
	f.apply("tc-6", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: m, Rate: 1000, Networks: []string{"t/n", "t/n"}}, state.NotMet) // twice
	if b, err := f.p.TransitPermits(f.s); err != nil || b.Revision != 0 || len(b.Permits) != 0 {
		t.Fatal("a refused grant changed the book", b, err)
	}
	f.apply("tc-7", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: m, Rate: 2000, Flows: 100, Networks: []string{"b/net", "a/net"}}, state.Applied)
	b, err := f.p.TransitPermits(f.s)
	if err != nil || len(b.Permits) != 1 {
		t.Fatal(b, err)
	}
	p, ok := b.PermitOf("node-c")
	if !ok || p.Rate != 2000 || p.Flows != 100 || p.Control || !slices.Equal(p.Networks, []string{"a/net", "b/net"}) {
		t.Fatalf("the permit kept %+v", p)
	}
	// Control traffic is T1: a permit for user packets only carries no sessions.
	all := func(string) bool { return true }
	if b.Carries("node-c", "node-a", "node-b", all) {
		t.Fatal("a permit without Control carried control traffic")
	}
	// The page shows what was granted.
	page := TransitPermitPageOf(b, func(string) bool { return false })
	if r := page.Permits[0]; r.Rate != 2000 || r.Flows != 100 || r.Control || len(r.Networks) != 2 {
		t.Fatalf("page %+v", r)
	}
	// A book with a permit that has no rate does not read.
	b.Permits[0].Rate = 0
	if b.valid(b.Cluster, b.Revision) {
		t.Fatal("a book with a permit without a rate is valid")
	}
}

// An entry that does not name the feature changes nothing.
func TestTransitPermitNeedsItsFeature(t *testing.T) {
	f := transitPermitFixture(t)
	f.features = false
	f.apply("tp-old", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-b"}, Rate: 1_000_000, Control: true}, state.Invalid)
	if b, err := f.p.TransitPermits(f.s); err != nil || b.Revision != 0 {
		t.Fatal(b, err)
	}
}

// The create over a deleted tenant takes that name's networks out of the
// permits; a permit left with nothing to carry goes.
func TestTransitPermitsWithoutATenant(t *testing.T) {
	b := TransitPermits{Permits: []TransitPermit{
		{Relay: "a", Networks: []string{"gone/n"}},
		{Relay: "b", Control: true, Networks: []string{"gone/n"}},
		{Relay: "c", Networks: []string{"gone-too/n", "gone/n"}},
	}}
	got, changed := b.withoutTenant("gone")
	if !changed || len(got) != 2 || got[0].Relay != "b" || got[0].Networks != nil || !slices.Equal(got[1].Networks, []string{"gone-too/n"}) {
		t.Fatal(got, changed)
	}
	if _, changed = b.withoutTenant("other"); changed {
		t.Fatal("changed for a tenant with no network in any permit")
	}
}
