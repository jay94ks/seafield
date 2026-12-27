// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

func policyAdoption(t *testing.T, kind string, d PolicyAdoption, rev uint64, replaces string) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: kind, OldID: d.Scope, OldRevision: rev, BundleID: "bundle-1", Replaces: replaces, Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func policyRemoval(kind, scope string, rev uint64, replaces string) exportbundle.Adoption {
	a := exportbundle.Adoption{Kind: kind, OldID: scope, OldRevision: rev, BundleID: "bundle-2", Replaces: replaces}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func networkSession(f *backupCoreFixture) {
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageVolumes, access.ManageCluster, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
}

func actionRefusal(t *testing.T, f *backupCoreFixture, action string, a exportbundle.Adoption, want string) {
	t.Helper()
	if _, res := f.try("admin", action, 0, a); res.Code != state.NotMet || !strings.Contains(res.Reason, want) {
		t.Fatalf("%s: %v %q, want a refusal naming %q", a.OldID, res.Code, res.Reason, want)
	}
}

// adopt-egress replaces one record's lists through the ordinary change, keeps
// the provenance beside the record, and answers a second import like every
// setting. The same lists write nothing; a change here makes the record
// "changed here" even after it was emptied.
func TestAdoptEgress(t *testing.T) {
	f := newBackupCore(t)
	networkSession(f)
	record := func(scope string) ([]string, []string) {
		t.Helper()
		b, err := f.p.Egress(f.s)
		if err != nil {
			t.Fatal(err)
		}
		if scope == "cluster" {
			return b.Cluster.Allow, b.Cluster.Deny
		}
		r := b.Tenants["tenant"]
		return r.Allow, r.Deny
	}
	first := policyAdoption(t, "egress", PolicyAdoption{Scope: "cluster", Allow: []string{"pkg.example.org"}, Deny: []string{"1.1.1.7"}}, 3, "")
	f.apply("eg-1", AdoptEgressAction, 0, first, state.Applied)
	if a, d := record("cluster"); !slices.Equal(a, []string{"pkg.example.org"}) || !slices.Equal(d, []string{"1.1.1.7"}) {
		t.Fatalf("adopted cluster record: %v %v", a, d)
	}
	if items, err := f.p.Adopted(f.s, "egress"); err != nil || items["cluster"] != (AdoptedItem{Digest: first.Digest, NewID: "cluster"}) {
		t.Fatalf("adopted list: %v %v", items, err)
	}
	actionRefusal(t, f, AdoptEgressAction, first, "already adopted")
	actionRefusal(t, f, AdoptEgressAction, policyAdoption(t, "egress", PolicyAdoption{Scope: "cluster", Allow: []string{"pkg.example.org"}, Deny: []string{"1.1.1.7"}}, 4, first.Digest), "already has this content")

	second := policyAdoption(t, "egress", PolicyAdoption{Scope: "cluster", Allow: []string{"api.example.com", "pkg.example.org"}}, 5, first.Digest)
	actionRefusal(t, f, AdoptEgressAction, policyAdoption(t, "egress", PolicyAdoption{Scope: "cluster", Allow: []string{"api.example.com"}}, 5, ""), "does not replace the adoption recorded")
	actionRefusal(t, f, AdoptEgressAction, policyAdoption(t, "egress", PolicyAdoption{Scope: "cluster", Allow: []string{"api.example.com"}}, 2, first.Digest), "older")
	f.apply("eg-2", AdoptEgressAction, 0, second, state.Applied)
	if a, d := record("cluster"); !slices.Equal(a, []string{"api.example.com", "pkg.example.org"}) || len(d) != 0 {
		t.Fatalf("replaced cluster record: %v %v", a, d)
	}

	// The tenant's record needs its tenant, and the record is its own.
	// An unknown tenant is refused before the reducer, by the authority check.
	if _, res := f.try("admin", AdoptEgressAction, 0, policyAdoption(t, "egress", PolicyAdoption{Scope: "tenant/nobody", Allow: []string{"api.example.com"}}, 1, "")); res.Code != state.Forbidden {
		t.Fatalf("a tenant nobody adopted: %v %q", res.Code, res.Reason)
	}
	tenant := policyAdoption(t, "egress", PolicyAdoption{Scope: "tenant/tenant", Allow: []string{"shop.example.com"}}, 2, "")
	f.apply("eg-3", AdoptEgressAction, 0, tenant, state.Applied)
	if a, _ := record("tenant"); !slices.Equal(a, []string{"shop.example.com"}) {
		t.Fatalf("adopted tenant record: %v", a)
	}

	// An ordinary change here: the next item is a change somebody made.
	b, _ := f.p.Egress(f.s)
	f.apply("eg-4", EgressAction, b.Cluster.Revision, clusterEgress(ListD{Add: []string{"extra.example.net"}}, ListD{}), state.Applied)
	actionRefusal(t, f, AdoptEgressAction, policyAdoption(t, "egress", PolicyAdoption{Scope: "cluster", Allow: []string{"x.example.com"}}, 6, second.Digest), "changed in this cluster")
	actionRefusal(t, f, AdoptEgressAction, policyRemoval("egress", "cluster", 0, second.Digest), "changed in this cluster")
	actionRefusal(t, f, AdoptEgressAction, policyAdoption(t, "egress", PolicyAdoption{Scope: "clusterapp/web", Allow: []string{"a.example.com"}, Deny: []string{"b.example.com"}}, 1, ""), "does not fit this cluster")
	actionRefusal(t, f, AdoptEgressAction, policyAdoption(t, "egress", PolicyAdoption{Scope: "clusterapp/nothing", Allow: []string{"a.example.com"}}, 1, ""), "is not the egress record")
}

// The adopt origin is valid only beside its provenance: one that is missing,
// that says takeback over an item with data, or that names another digest, is
// not read.
func TestEgressCheckpointBindsTheAdoptOrigin(t *testing.T) {
	f := newBackupCore(t)
	f.apply("eg-1", AdoptEgressAction, 0, policyAdoption(t, "egress", PolicyAdoption{Scope: "cluster", Allow: []string{"pkg.example.org"}}, 1, ""), state.Applied)
	disk, err := f.p.egress(f.s)
	if err != nil || disk.Last == nil || disk.Last.Origin.Change.Action != AdoptEgressAction || !egressAdoptOrigin(disk.Last, disk.Adopted) {
		t.Fatalf("last: %+v %v", disk.Last, err)
	}
	prov := disk.Adopted["cluster"]
	takeback, other := prov, prov
	takeback.TakenBack = true
	other.ExportDigest = strings.Repeat("0", 64)
	for name, adopted := range map[string]map[string]PolicyAdopted{
		"no provenance":      nil,
		"another record":     {"tenant/tenant": prov},
		"takeback over data": {"cluster": takeback},
		"another digest":     {"cluster": other},
	} {
		if egressAdoptOrigin(disk.Last, adopted) {
			t.Fatalf("%s: the adopt origin was accepted", name)
		}
	}
	// A takeback needs an item without data, and the other way round.
	gone := *disk.Last
	gone.Origin.Change.Payload, _ = json.Marshal(policyRemoval("egress", "cluster", 0, prov.ExportDigest))
	if !egressAdoptOrigin(&gone, map[string]PolicyAdopted{"cluster": takeback}) || egressAdoptOrigin(&gone, map[string]PolicyAdopted{"cluster": prov}) {
		t.Fatal("a takeback item is bound to a takeback record only")
	}
}

// The event of an adopt origin comes from its item and does not fail.
func TestEgressAdoptionEventSummary(t *testing.T) {
	f := newBackupCore(t)
	before := f.s
	f.apply("eg-1", AdoptEgressAction, 0, policyAdoption(t, "egress", PolicyAdoption{Scope: "cluster", Allow: []string{"pkg.example.org"}, Deny: []string{"1.1.1.7"}}, 1, ""), state.Applied)
	var kinds []string
	var detail eventlog.Detail
	if err := egressEvents(f.p, before, f.s, func(kind, _ string, _ eventlog.Target, d eventlog.Detail) { kinds, detail = append(kinds, kind), d }); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 1 || kinds[0] != "cluster-egress-changed" || detail.Reason != "allow +pkg.example.org; deny +1.1.1.7" {
		t.Fatal(kinds, detail)
	}
}

// Through the real importer: first adoption, a changed record, a record that
// left (taken back), nothing the second time, and the record back again.
func TestEgressSecondExportThroughTheImporter(t *testing.T) {
	f := newBackupCore(t)
	tg := &reducerTarget{t: t, f: f}
	ctx := context.Background()
	bundle := func(id string, items ...PolicyAdoption) exportbundle.Bundle {
		b := exportbundle.Bundle{ID: id}
		for i, d := range items {
			data, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			b.Items = append(b.Items, exportbundle.Item{Kind: "egress", OldID: d.Scope, OldRevision: uint64(i + 3), Data: data})
		}
		return b
	}
	run := func(b exportbundle.Bundle) string {
		t.Helper()
		steps, err := exportbundle.Import(ctx, tg, b)
		if err != nil {
			t.Fatalf("import %s: %v (%s)", b.ID, err, stepsOf(steps))
		}
		return stepsOf(steps)
	}
	one := PolicyAdoption{Scope: "cluster", Allow: []string{"pkg.example.org"}}
	two := PolicyAdoption{Scope: "cluster", Allow: []string{"api.example.com", "pkg.example.org"}}
	for i, w := range []struct {
		b     exportbundle.Bundle
		steps string
	}{
		{bundle("b1", one), "adopt cluster"},
		{bundle("b1", one), "skip cluster"},
		{bundle("b2", two), "replace cluster"},
		{bundle("b3"), "remove cluster"},
		{bundle("b3"), ""},
		{bundle("b2", two), "adopt cluster"},
	} {
		if got := run(w.b); got != w.steps {
			t.Fatalf("step %d: %q, want %q", i, got, w.steps)
		}
	}
	if b, _ := f.p.Egress(f.s); !slices.Equal(b.Cluster.Allow, []string{"api.example.com", "pkg.example.org"}) {
		t.Fatalf("after it came back: %v", b.Cluster.Allow)
	}
	run(bundle("b4"))
	if b, _ := f.p.Egress(f.s); len(b.Cluster.Allow) != 0 || b.Cluster.Revision != 0 {
		t.Fatalf("after the takeback: %+v", b.Cluster)
	}
	f.apply("eg-here", EgressAction, 0, clusterEgress(ListD{Add: []string{"mine.example.net"}}, ListD{}), state.Applied)
	if _, err := exportbundle.Import(ctx, tg, bundle("b2", two)); err == nil || !strings.Contains(err.Error(), "changed in this cluster") {
		t.Fatalf("an item over a record changed here: %v", err)
	}
}
