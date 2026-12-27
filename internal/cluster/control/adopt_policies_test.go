// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// importTargetOnCore sends an import's requests to the reducer, as the
// importer does to a cluster.
type importTargetOnCore struct {
	f       *backupCoreFixture
	actions map[string]string
	n       int
	refused string
}

func (t *importTargetOnCore) Adopted(_ context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	out := map[string]exportbundle.Adopted{}
	if _, ours := t.actions[kind]; !ours {
		return out, nil
	}
	items, err := t.f.p.Adopted(t.f.s, kind)
	for id, i := range items {
		out[id] = exportbundle.Adopted{Digest: i.Digest, NewID: i.NewID}
	}
	return out, err
}

func (t *importTargetOnCore) Adopt(_ context.Context, a exportbundle.Adoption) (string, error) {
	t.f.t.Helper()
	if _, r := t.f.try("admin", t.actions[a.Kind], 0, a); r.Code != state.Applied {
		t.refused = r.Reason
		return "", fmt.Errorf("refused: %v %s", r.Code, r.Reason)
	}
	t.n++
	t.f.apply(fmt.Sprintf("import-%d", t.n), t.actions[a.Kind], 0, a, state.Applied)
	return a.OldID, nil
}

func (t *importTargetOnCore) CanReplace(string) bool { return true }

func policyBundle(t *testing.T, items map[string]any) exportbundle.Bundle {
	t.Helper()
	b := exportbundle.Bundle{ID: "bundle-1"}
	ids := map[string]string{"backup-stores": "node-a/nightly", "diagnostics-read": "admin", "image-merge": "node-a", "node-shell": "policy"}
	for _, kind := range slices.Sorted(maps.Keys(items)) {
		raw, err := json.Marshal(items[kind])
		if err != nil {
			t.Fatal(err)
		}
		b.Items = append(b.Items, exportbundle.Item{Kind: kind, OldID: ids[kind], OldRevision: 1, Data: raw})
	}
	return b
}

func policyItems(keep uint32, sessions int) map[string]any {
	return map[string]any{
		"backup-stores":    BackupStoreAdoption{Node: "node-a", Name: "nightly", Path: "/srv/nightly", AllTenants: true, Keep: keep},
		"diagnostics-read": DiagnosticsReadAdoption{User: "admin", Nodes: []string{"node-a"}},
		"image-merge":      ImageMergeAdoption{Node: "node-a"},
		"node-shell":       NodeShellAdoption{Enabled: false, MaxSessions: sessions, IdleSeconds: 1800},
	}
}

// The settings of an export are adopted by name, a second import replaces what
// changed and takes back what is gone, a repeated import does nothing, and an
// item that comes back is adopted again.
func TestAdoptNodeSettingsAcrossImports(t *testing.T) {
	f := newBackupCore(t)
	f.apply("adopt-node", AdoptNodeAction, 0, nodeAdoption(t, NodeAdoptionData{Name: "node-a"}, 3), state.Applied)
	target := &importTargetOnCore{f: f, actions: map[string]string{"backup-stores": AdoptBackupStoreAction, "diagnostics-read": AdoptDiagnosticsReadAction, "image-merge": AdoptImageMergeAction, "node-shell": AdoptNodeShellAction}}
	ctx := context.Background()
	run := func(b exportbundle.Bundle) map[string]int {
		t.Helper()
		steps, err := exportbundle.Import(ctx, target, b)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]int{}
		for _, s := range steps {
			got[s.Action]++
		}
		return got
	}
	check := func(keep uint32, sessions int) {
		t.Helper()
		stores, err := f.p.BackupStores(f.s)
		if err != nil || len(stores.Stores) != 1 || stores.Stores[0].Keep != keep {
			t.Fatalf("stores: %+v %v", stores, err)
		}
		reads, err := f.p.DiagnosticsReads(f.s)
		if err != nil || !reads.Allows("admin", "node-a") {
			t.Fatalf("grants: %+v %v", reads, err)
		}
		merge, err := f.p.ImageMerge(f.s)
		if err != nil || !merge.Enabled("node-a") {
			t.Fatalf("image merge: %+v %v", merge, err)
		}
		shell, err := f.p.NodeShells(f.s)
		if err != nil || shell.Policy.MaxSessions != sessions {
			t.Fatalf("node shell: %+v %v", shell.Policy, err)
		}
	}

	first := policyBundle(t, policyItems(2, 8))
	if got := run(first); got["adopt"] != 4 {
		t.Fatalf("first: %v", got)
	}
	check(2, 8)
	if got := run(first); got["skip"] != 4 {
		t.Fatalf("again: %v", got)
	}
	if got := run(policyBundle(t, policyItems(3, 9))); got["replace"] != 2 || got["skip"] != 2 {
		t.Fatalf("second: %v", got)
	}
	check(3, 9)

	if got := run(policyBundle(t, nil)); got["remove"] != 4 {
		t.Fatalf("gone: %v", got)
	}
	stores, _ := f.p.BackupStores(f.s)
	reads, _ := f.p.DiagnosticsReads(f.s)
	merge, _ := f.p.ImageMerge(f.s)
	shell, err := f.p.NodeShells(f.s)
	if err != nil || len(stores.Stores) != 0 || len(reads.Grants) != 0 || len(merge.On) != 0 || shell.Policy.MaxSessions != 4 {
		t.Fatalf("after removal: %+v %+v %+v %+v %v", stores, reads, merge, shell.Policy, err)
	}
	if got := run(policyBundle(t, nil)); len(got) != 0 {
		t.Fatalf("gone again: %v", got)
	}
	if got := run(first); got["adopt"] != 4 {
		t.Fatalf("back: %v", got)
	}
	check(2, 8)

	// A grant of no server is refused, not applied without a record.
	empty := policyItems(2, 8)
	empty["diagnostics-read"] = DiagnosticsReadAdoption{User: "admin"}
	if _, err := exportbundle.Import(ctx, target, policyBundle(t, empty)); err == nil || !strings.Contains(err.Error(), "names no server") {
		t.Fatalf("a grant of no server: %v", err)
	}

	// Changed here since: neither replaced nor taken back.
	stores, err = f.p.BackupStores(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("admin-store", SetBackupStoreAction, stores.Revision, BackupStoreSet{Node: "node-a", Name: "nightly", Keep: func() *uint32 { v := uint32(7); return &v }()}, state.Applied)
	if _, err := exportbundle.Import(ctx, target, policyBundle(t, policyItems(5, 8))); err == nil {
		t.Fatal("a store changed here was replaced")
	}
}
