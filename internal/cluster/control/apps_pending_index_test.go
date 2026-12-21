// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"maps"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

func init() { appPendingVerify = true }

func pendingSnapshot(a Apps) (stages, removes map[string][]string) {
	x := a.pendingIndex()
	stages, removes = map[string][]string{}, map[string][]string{}
	for k, apps := range x.stages {
		stages[k] = slices.Sorted(maps.Keys(apps))
	}
	for k, apps := range x.removes {
		removes[k] = slices.Sorted(maps.Keys(apps))
	}
	return stages, removes
}

// The pending-command index is derived: the one kept in step by setEntry, the
// one of an owned copy, and the one built from the entries of a book decoded
// from an encoded state (a snapshot restore) are the same, and they equal a
// full read of the entries at every point of a retirement.
func TestPendingIndexIsDerivedAndRestored(t *testing.T) {
	f, scope := standaloneCoreFixture(t, "temp")
	key := deployment.ResourceKey("task", "tenant", scope, "debug")
	managedDNSTaskCoreSubmit(t, f, scope, deployment.ResourceKey("network-ref", "tenant", scope, "lan/node-a"), true, state.Applied)
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	managedDNSTaskCoreSubmit(t, f, scope, key, true, state.Applied)
	q := standaloneReportCore(t, f, scope, "expire", "ttl", 3602)
	report, err := q.Command()
	if err != nil {
		t.Fatal(err)
	}
	applyRestartCore(t, f, report, state.Applied)

	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	_, removes := pendingSnapshot(apps)
	i, _ := apps.Inventory("tenant", scope)
	m, found := i.Removal(key, "drain")
	if !found || m.Command.Key == "" {
		t.Fatal("the scenario has no drain mutation")
	}
	// An undispatched mutation waits for nothing.
	if _, listed := removes[m.Command.Key]; listed {
		t.Fatal("an unsent mutation is indexed as pending")
	}

	// Dispatch the drain: now the mutation waits for its original command.
	retirement, _ := i.Retirement()
	r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: q.Reporter, Tenant: "tenant", App: scope, Operation: retirement.ID, Key: key, Action: "retire-send", Retire: &AppRetirementProgress{Phase: "drain"}, Expected: i.Revision(), At: 3603, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: "pending-index-send"}
	r.Signature = ed25519.Sign(f.node, AppProgressBytes(r))
	send, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	applyRestartCore(t, f, send, state.Applied)
	if apps, err = f.p.Apps(f.s); err != nil {
		t.Fatal(err)
	}
	if _, removes = pendingSnapshot(apps); len(removes[m.Command.Key]) != 1 {
		t.Fatal("a dispatched mutation is not indexed", removes)
	}

	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := state.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.p.Apps(restored)
	if err != nil {
		t.Fatal(err)
	}
	owned, err := apps.owned()
	if err != nil {
		t.Fatal(err)
	}
	ws, wr := pendingSnapshot(apps)
	for name, other := range map[string]Apps{"restored": again, "owned": owned} {
		gs, gr := pendingSnapshot(other)
		if len(gs) != len(ws) || len(gr) != len(wr) {
			t.Fatalf("%s index differs: %v %v want %v %v", name, gs, gr, ws, wr)
		}
		for k, v := range ws {
			if !slices.Equal(gs[k], v) {
				t.Fatalf("%s stage index differs at %s", name, k)
			}
		}
		for k, v := range wr {
			if !slices.Equal(gr[k], v) {
				t.Fatalf("%s removal index differs at %s", name, k)
			}
		}
	}

	// setEntry keeps a built index in step: put the same entry back, then an
	// entry with its inventory unchanged, and the index still equals a rebuild.
	built := owned
	built.pendingIndex()
	built.setEntry(appKey("tenant", scope), built.entry(appKey("tenant", scope)))
	rs, rr := pendingSnapshot(built)
	fresh := Apps{appEntries: built.appEntries}
	fs, fr := pendingSnapshot(fresh)
	if len(rs) != len(fs) || len(rr) != len(fr) {
		t.Fatal("setEntry left the index different from a rebuild", rs, rr, fs, fr)
	}
	for k, v := range fs {
		if !slices.Equal(rs[k], v) {
			t.Fatal("stage index differs after setEntry", k)
		}
	}
	for k, v := range fr {
		if !slices.Equal(rr[k], v) {
			t.Fatal("removal index differs after setEntry", k)
		}
	}
}
