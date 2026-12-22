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
	return f
}

// A relay carries the pairs among the members named in its permit and no
// other pair; a replaced permit replaces, a revoked one is gone.
func TestTransitPermitGrantCarriesOnlyThePermittedPairs(t *testing.T) {
	f := transitPermitFixture(t)
	all := func(string) bool { return true }
	f.apply("tp-1", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: []string{"node-b", "node-a"}}, state.Applied)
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
	f.apply("tp-2", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-b", "node-x"}}, state.NotMet)
	f.apply("tp-3", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-a", Members: []string{"node-b", "node-c"}}, state.Applied)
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
	f.apply("tr-1", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-b"}}, state.Applied)
	// Stale revision, a relay listing itself, one member, a duplicate, an
	// unknown node and a malformed payload are each refused.
	f.apply("tr-2", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-a", Members: []string{"node-b", "node-c"}}, state.ConditionFailed)
	f.apply("tr-3", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-c"}}, state.NotMet)
	f.apply("tr-4", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a"}}, state.NotMet)
	f.apply("tr-5", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-a"}}, state.NotMet)
	f.apply("tr-6", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "node-zz", Members: []string{"node-a", "node-b"}}, state.NotMet)
	f.apply("tr-7", GrantTransitPermitAction, 1, TransitPermitGrant{Relay: "", Members: nil}, state.Invalid)
	f.apply("tr-8", RevokeTransitPermitAction, 1, TransitPermitRevoke{Relay: "node-a"}, state.NotMet)
	if b, err := f.p.TransitPermits(f.s); err != nil || b.Revision != 1 || len(b.Permits) != 1 {
		t.Fatal(b, err)
	}
}

func TestTransitPermitNeedsAClusterManager(t *testing.T) {
	f := transitPermitFixture(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("tm-1", GrantTransitPermitAction, 0, TransitPermitGrant{Relay: "node-c", Members: []string{"node-a", "node-b"}}, state.Forbidden)
}
