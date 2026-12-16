// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

func diskNamesFeature(t *testing.T) buildinfo.Features {
	t.Helper()
	f, ok := buildinfo.NewFeatures(buildinfo.StorageDiskNamesV1)
	if !ok {
		t.Fatal("feature not accepted")
	}
	return f
}

// A "<disk>:/path" storage root is taken only by an entry that carries the
// storage-disk-names feature; without it the entry keeps the verdict older
// builds give a path that is not absolute.
func TestStorageDiskNameRootNeedsTheFeature(t *testing.T) {
	f := newNodeStorageFixture(t)
	d := nodestorage.Definition{Node: "node-a", ID: "hdd", Path: "disk2:/data", Tenants: []string{"tenant"}}
	f.features = buildinfo.Features{}
	f.apply("admin", "add-node-storage", 0, d, state.ConditionFailed)
	f.features = diskNamesFeature(t)
	f.apply("admin", "add-node-storage", 0, d, state.Applied)
	if got := f.root().Definition.Path; got != "disk2:/data" {
		t.Fatal("stored as written expected, got", got)
	}
	// The written form is what overlaps: the same name under it is refused.
	inner := nodestorage.Definition{Node: "node-a", ID: "inner", Path: "disk2:/data/inner", Tenants: []string{"tenant"}}
	f.apply("admin", "add-node-storage", 1, inner, state.ConditionFailed)
}

// commandFeatures stamps the feature on exactly the entries that need it.
func TestStorageDiskNameFeatureStamp(t *testing.T) {
	f := newNodeStorageFixture(t)
	for path, want := range map[string]bool{"disk2:/data": true, "disk2:": true, "/mnt/hdd": false} {
		raw, err := ChangeBytes("add-node-storage", "admin", 0, nodestorage.Definition{Node: "node-a", ID: "x", Path: path})
		if err != nil {
			t.Fatal(err)
		}
		op := UserOperation{Schema: 1, Session: f.sessions["admin"], At: 2, Epoch: 1, RequestID: "r"}
		if err := json.Unmarshal(raw, &op.Change); err != nil {
			t.Fatal(err)
		}
		got, err := commandFeatures(op)
		if err != nil {
			t.Fatal(err)
		}
		if used := got.Within(buildinfo.From(buildinfo.StorageDiskNamesV1)); used != want {
			t.Fatal(path, "feature stamped", used, "want", want)
		}
	}
}

// A node-path backup store on a disk by name follows the same rule.
func TestBackupStoreDiskNameNeedsTheFeature(t *testing.T) {
	f := newBackupCore(t)
	add := BackupStoreAdd{Kind: BackupStoreNodePath, Node: "node-a", Name: "disk2", Path: "disk2:/backups", Tenants: []string{"tenant"}, Keep: 2}
	f.features = false
	f.apply("no-feature", AddBackupStoreAction, 0, add, state.Invalid)
	f.features = true
	f.apply("with-feature", AddBackupStoreAction, 0, add, state.Applied)
	if v := f.stores(); len(v.Stores) != 2 || v.Stores[1].Path != "disk2:/backups" {
		t.Fatal(v)
	}
}
