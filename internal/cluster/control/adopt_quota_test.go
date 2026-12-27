// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"net/netip"

	"context"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/access"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

func quotaAdoption(t *testing.T, tenant, node string, memory uint64, rev uint64, replaces string) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(QuotaAdoption{Tenant: tenant, Node: node, CPU: 8, Memory: memory, Networks: 4, MaxConsumers: 8, PacketQueuePackets: 4, PacketQueueBytes: 8192})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "quotas", OldID: tenant + "/" + node, OldRevision: rev, BundleID: "bundle-1", Replaces: replaces, Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func quotaRefusal(t *testing.T, f *backupCoreFixture, id string, a exportbundle.Adoption, want string) {
	t.Helper()
	if _, res := f.try("admin", AdoptQuotaAction, 0, a); res.Code != state.NotMet || !strings.Contains(res.Reason, want) {
		t.Fatalf("%s: %v %q, want a refusal naming %q", id, res.Code, res.Reason, want)
	}
}

// adopt-quota registers a node limit with its provenance through the same Set
// as set-node-quota: the same export again is "already"; a second import
// replaces it only when it names the digest it replaces, is not older, and
// nobody changed the limit here; a limit somebody set here is never taken
// over; and an item that left the export takes its limit back (see the importer test).
func TestAdoptQuotaSecondImport(t *testing.T) {
	f := newBackupCore(t)
	joinTestNodeB(t, f)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
	limit := func(tenant, node string) tenancy.NodeLimit {
		t.Helper()
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		l, _ := r.Quotas.Limit(tenant, node)
		return l
	}

	first := quotaAdoption(t, "", "node-a", 80, 3, "")
	f.apply("q-1", AdoptQuotaAction, 0, first, state.Applied)
	if l := limit("", "node-a"); l.Adopted == nil || l.Adopted.ExportDigest != first.Digest || l.Adopted.OldID != "/node-a" || l.Capacity != (workload.Resources{CPU: 8, Memory: 80}) {
		t.Fatalf("adopted limit: %+v", l)
	}
	items, err := f.p.Adopted(f.s, "quotas")
	if err != nil || items["/node-a"] != (AdoptedItem{Digest: first.Digest, NewID: "/node-a"}) {
		t.Fatalf("adopted list: %v %v", items, err)
	}
	if _, res := f.try("admin", AdoptQuotaAction, 0, first); res.Code != state.NotMet || !strings.Contains(res.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", res.Code, res.Reason)
	}

	// A tenant's limit follows its node-wide one, and its tenant must exist.
	f.apply("q-tenant", AdoptQuotaAction, 0, quotaAdoption(t, "tenant", "node-a", 40, 1, ""), state.Applied)
	quotaRefusal(t, f, "unknown tenant", quotaAdoption(t, "ghost", "node-a", 40, 1, ""), "not adopted yet")
	quotaRefusal(t, f, "node not re-registered", quotaAdoption(t, "", "node-z", 40, 1, ""), "was not re-registered")

	// Another digest has to name the one it replaces, and not be older.
	second := quotaAdoption(t, "", "node-a", 120, 4, first.Digest)
	quotaRefusal(t, f, "no replaces", quotaAdoption(t, "", "node-a", 120, 4, ""), "does not replace")
	quotaRefusal(t, f, "other replaces", quotaAdoption(t, "", "node-a", 120, 4, "other"), "does not replace")
	quotaRefusal(t, f, "older", quotaAdoption(t, "", "node-a", 120, 2, first.Digest), "older")
	f.apply("q-2", AdoptQuotaAction, 0, second, state.Applied)
	if l := limit("", "node-a"); l.Adopted == nil || l.Adopted.ExportDigest != second.Digest || l.Capacity.Memory != 120 {
		t.Fatalf("replaced limit: %+v", l)
	}

	// An administrator changes it here: a later replacement does not take it over.
	changed := limit("", "node-a")
	changed.Capacity.Memory = 200
	expected := changed.Revision
	changed.Revision, changed.Adopted = 0, nil
	f.apply("q-admin", "set-node-quota", expected, changed, state.Applied)
	if l := limit("", "node-a"); l.Adopted != nil || l.Capacity.Memory != 200 {
		t.Fatalf("a limit set here keeps no adoption: %+v", l)
	}
	quotaRefusal(t, f, "changed", quotaAdoption(t, "", "node-a", 90, 5, second.Digest), "changed in this cluster")

	// A limit somebody set here is never taken over, an adopted one is not forged by a payload.
	f.apply("q-b", "set-node-quota", 0, tenancy.NodeLimit{Node: "node-b", Capacity: workload.Resources{CPU: 8, Memory: 80}, Networks: 4, Adopted: &tenancy.Adopted{ExportDigest: first.Digest, OldID: "/node-b"}}, state.Applied)
	if l := limit("", "node-b"); l.Adopted != nil {
		t.Fatalf("set-node-quota stored a claimed adoption: %+v", l)
	}
	quotaRefusal(t, f, "set here", quotaAdoption(t, "", "node-b", 90, 1, ""), "already has a limit")
}

// The same through the real importer: the first export adopts, a changed item
// replaces, the same again has nothing to do.
func TestQuotaSecondExportThroughTheImporter(t *testing.T) {
	f := newBackupCore(t)
	joinTestNodeB(t, f)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
	tg := &reducerTarget{t: t, f: f, nodesElsewhere: true}
	bundle := func(id string, memory uint64, rev uint64) exportbundle.Bundle {
		data, err := json.Marshal(QuotaAdoption{Node: "node-a", CPU: 8, Memory: memory, Networks: 4, MaxConsumers: 8, PacketQueuePackets: 4, PacketQueueBytes: 8192})
		if err != nil {
			t.Fatal(err)
		}
		return exportbundle.Bundle{ID: id, Items: []exportbundle.Item{{Kind: "quotas", OldID: "/node-a", OldRevision: rev, Data: data}}}
	}
	run := func(b exportbundle.Bundle) string {
		t.Helper()
		steps, err := exportbundle.Import(context.Background(), tg, b)
		if err != nil {
			t.Fatalf("import %s: %v (%s)", b.ID, err, stepsOf(steps))
		}
		return stepsOf(steps)
	}
	for i, want := range []struct {
		b     exportbundle.Bundle
		steps string
	}{
		{bundle("b1", 80, 3), "adopt /node-a"},
		{bundle("b1", 80, 3), "skip /node-a"},
		{bundle("b2", 120, 4), "replace /node-a"},
	} {
		if got := run(want.b); got != want.steps {
			t.Fatalf("step %d: %q, want %q", i, got, want.steps)
		}
	}
}

func quotaBundle(t *testing.T, id string, items map[string]QuotaAdoption) exportbundle.Bundle {
	t.Helper()
	b := exportbundle.Bundle{ID: id}
	for oldID, d := range items {
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		b.Items = append(b.Items, exportbundle.Item{Kind: "quotas", OldID: oldID, OldRevision: 2, Data: data})
	}
	return b
}

// An item that left the export (a tenant or a server removed between the two
// exports) takes its limit back, tenant limit and node-wide one alike, and a
// limit something is reserved under is refused with its limit left as it is.
func TestQuotaLeavingTheExportIsTakenBack(t *testing.T) {
	f := newBackupCore(t)
	joinTestNodeB(t, f)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)
	tg := &reducerTarget{t: t, f: f, nodesElsewhere: true}
	ctx := context.Background()
	limit := func(tenant, node string) tenancy.NodeLimit {
		t.Helper()
		r, err := f.p.Resources(f.s)
		if err != nil {
			t.Fatal(err)
		}
		l, _ := r.Quotas.Limit(tenant, node)
		return l
	}
	both := map[string]QuotaAdoption{
		"/node-a":       {Node: "node-a", CPU: 8, Memory: 80, Networks: 4, MaxConsumers: 8, PacketQueuePackets: 4, PacketQueueBytes: 8192},
		"tenant/node-a": {Tenant: "tenant", Node: "node-a", CPU: 4, Memory: 40, Networks: 2, MaxConsumers: 8, PacketQueuePackets: 4, PacketQueueBytes: 8192},
	}
	if steps, err := exportbundle.Import(ctx, tg, quotaBundle(t, "b1", both)); err != nil || stepsOf(steps) != "adopt /node-a, adopt tenant/node-a" {
		t.Fatalf("first: %s %v", stepsOf(steps), err)
	}

	// The tenant limit is gone from the second export: it is taken back and
	// the node-wide one stays.
	onlyNode := map[string]QuotaAdoption{"/node-a": both["/node-a"]}
	steps, err := exportbundle.Import(ctx, tg, quotaBundle(t, "b1", onlyNode))
	if err != nil || stepsOf(steps) != "skip /node-a, remove tenant/node-a" {
		t.Fatalf("tenant limit gone: %s %v", stepsOf(steps), err)
	}
	if l := limit("tenant", "node-a"); !l.Default || l.Revision != 0 {
		t.Fatalf("the tenant limit was not taken back: %+v", l)
	}
	if l := limit("", "node-a"); l.Adopted == nil {
		t.Fatalf("the node-wide limit went with it: %+v", l)
	}
	if items, _ := f.p.Adopted(f.s, "quotas"); len(items) != 1 {
		t.Fatalf("a taken-back limit is still listed: %v", items)
	}

	// A network held on the node keeps its limit: refused, the limit stays.
	network := tenancy.TUNDefinition{Tenant: "tenant", Name: "held", Members: []tenancy.TUNNode{
		{Node: "node-a", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.85.1.0/24"), Gateway: netip.MustParseAddr("10.85.1.1"), MTU: 1280}}},
	}}
	r, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageNetwork)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	managedDNSChange(t, f, "held-net", "create-tun-network", r.Networks.Revision(), network, state.Applied)
	_, err = exportbundle.Import(ctx, tg, quotaBundle(t, "b2", nil))
	if err == nil || !strings.Contains(err.Error(), "is in use") {
		t.Fatalf("a limit in use: %v", err)
	}
	if l := limit("", "node-a"); l.Adopted == nil {
		t.Fatalf("a refused takeback changed the limit: %+v", l)
	}
}
