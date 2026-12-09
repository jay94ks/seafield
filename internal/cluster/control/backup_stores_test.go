// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
)

func (f *backupCoreFixture) stores() BackupStoresView {
	f.t.Helper()
	v, err := f.p.ReadBackupStores(f.s, f.session, 2, BackupStoresQuery{})
	if err != nil || !v.Valid() {
		f.t.Fatal(v, err)
	}
	return v
}

func (f *backupCoreFixture) beginIn(id, store string, want state.Code) {
	f.apply(fmt.Sprintf("begin-%s-%d", id, f.s.Index()), "begin-volume-backup", f.core().Revision(), VolumeBackupBegin{Scope: f.scope, ID: id, MaxBytes: 65536, MaxEntries: 16, Compatibility: [32]byte{1}, Store: store}, want)
}

func (f *backupCoreFixture) wideLimits() {
	for _, tenant := range []string{"", "tenant"} {
		f.apply("limit-"+tenant, "set-volume-backup-limit", 0, VolumeBackupLimit{Tenant: tenant, Node: "node-a", Bytes: 1 << 20, Count: 8}, state.Applied)
	}
}

func TestBackupStoresBookAndDefaultStore(t *testing.T) {
	f := newBackupCore(t)
	f.features = true
	v := f.stores()
	if v.Revision != 0 || len(v.Stores) != 1 || v.Stores[0].ID() != "node-a/default" || !v.Stores[0].Default || v.Stores[0].Recorded || !v.Stores[0].AllTenants || v.Stores[0].Path != "" {
		t.Fatal(v)
	}
	add := BackupStoreAdd{Kind: BackupStoreNodePath, Node: "node-a", Name: "disk2", Path: "/mnt/disk2/backups", Tenants: []string{"tenant"}, Keep: 2}
	bad := add
	bad.Path = "relative/dir"
	f.apply("add-relative", AddBackupStoreAction, 0, bad, state.Invalid)
	bad.Path = "/var/lib/sfc/backups"
	f.apply("add-state", AddBackupStoreAction, 0, bad, state.BackupStorePathReserved)
	bad.Path = "/var"
	f.apply("add-over-state", AddBackupStoreAction, 0, bad, state.BackupStorePathReserved)
	bad = add
	bad.Name = DefaultBackupStore
	f.apply("add-default", AddBackupStoreAction, 0, bad, state.Invalid)
	bad = add
	bad.Node = "node-z"
	f.apply("add-unknown-node", AddBackupStoreAction, 0, bad, state.NotMet)
	bad = add
	bad.Tenants = []string{"nobody"}
	f.apply("add-unknown-tenant", AddBackupStoreAction, 0, bad, state.NotMet)
	before := f.s
	f.apply("add", AddBackupStoreAction, 0, add, state.Applied)
	f.apply("add-again", AddBackupStoreAction, 1, add, state.NotMet)
	nested := add
	nested.Name, nested.Path = "nested", "/mnt/disk2/backups/inner"
	f.apply("add-nested", AddBackupStoreAction, 1, nested, state.BackupStorePathReserved)
	var kinds []string
	var target eventlog.Target
	var detail eventlog.Detail
	if err := backupStoresEvents(f.p, before, f.s, func(kind, _ string, t eventlog.Target, d eventlog.Detail) {
		kinds, target, detail = append(kinds, kind), t, d
	}); err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 1 || kinds[0] != "backup-stores-changed" || target.Node != "node-a" || detail.Resource != "disk2" || detail.State != "added" || detail.ToVersion != 1 {
		t.Fatal(kinds, target, detail)
	}
	v = f.stores()
	if v.Revision != 1 || len(v.Stores) != 2 || v.Stores[1].ID() != "node-a/disk2" || !v.Stores[1].Recorded || v.Stores[1].Path != add.Path {
		t.Fatal(v)
	}
	// A tenant reader sees the stores it may use, without paths.
	tv, err := f.p.ReadBackupStores(f.s, f.session, 2, BackupStoresQuery{Tenant: "tenant"})
	if err != nil || !tv.Valid() || tv.Admin || len(tv.Stores) != 2 || tv.Stores[1].Path != "" {
		t.Fatal(tv, err)
	}
	// The default store records only once it changes, and cannot go.
	no := false
	f.apply("default-closed", SetBackupStoreAction, 1, BackupStoreSet{Node: "node-a", Name: DefaultBackupStore, AllTenants: &no}, state.Applied)
	if v = f.stores(); v.Revision != 2 || !v.Stores[0].Recorded || v.Stores[0].AllTenants {
		t.Fatal(v)
	}
	f.apply("default-remove", RemoveBackupStoreAction, 2, BackupStoreSelection{Node: "node-a", Name: DefaultBackupStore}, state.Invalid)
	f.apply("set-nothing", SetBackupStoreAction, 2, BackupStoreSet{Node: "node-a", Name: "disk2"}, state.Invalid)
	f.apply("set-stale", SetBackupStoreAction, 1, BackupStoreSet{Node: "node-a", Name: "disk2", AddTenants: []string{"tenant"}}, state.ConditionFailed)
	f.apply("set-twice", SetBackupStoreAction, 2, BackupStoreSet{Node: "node-a", Name: "disk2", AddTenants: []string{"tenant"}}, state.NotMet)
	f.apply("remove", RemoveBackupStoreAction, 2, BackupStoreSelection{Node: "node-a", Name: "disk2"}, state.Applied)
	if v = f.stores(); v.Revision != 3 || len(v.Stores) != 1 {
		t.Fatal(v)
	}
}

func TestVolumeBackupChoosesStoreAndKeepsRetention(t *testing.T) {
	f := newBackupCore(t)
	f.features = true
	f.wideLimits()
	// A store name needs the book.
	f.beginIn("missing", "disk2", state.ConditionFailed)
	f.apply("add", AddBackupStoreAction, 0, BackupStoreAdd{Kind: BackupStoreNodePath, Node: "node-a", Name: "disk2", Path: "/mnt/disk2/backups", Tenants: []string{"tenant"}, Keep: 2}, state.Applied)
	f.beginIn("default", DefaultBackupStore, state.Invalid)
	// A default-store backup keeps the binding it had before the book.
	f.begin("plain", state.Applied)
	if j, _ := f.view().Backup(f.scope, "plain"); j.Binding.Store != nil {
		t.Fatal("default store recorded in binding", j.Binding.Store)
	}
	f.commitReport(f.report("plain", "ready"), state.Applied)
	for _, id := range []string{"a1", "a2", "a3"} {
		f.beginIn(id, "disk2", state.Applied)
		j, _ := f.view().Backup(f.scope, id)
		if j.Binding.Store == nil || *j.Binding.Store != (BackupStoreRef{Node: "node-a", Name: "disk2", Path: "/mnt/disk2/backups"}) {
			t.Fatal(j.Binding.Store)
		}
		f.commitReport(f.report(id, "ready"), state.Applied)
	}
	// Keep 2: the third Ready backup in disk2 deleted the oldest there; the
	// default store's backup is not counted.
	phases := map[string]string{}
	for _, j := range f.view().Backups() {
		phases[j.Binding.ID] = j.Phase + "/" + j.DeletedBy
	}
	if phases["a1"] != "Deleting/retention" || phases["a2"] != "Ready/" || phases["a3"] != "Ready/" || phases["plain"] != "Ready/" {
		t.Fatal(phases)
	}
	page, _, err := f.view().BackupPage(backupCatalog(t, f), "admin", "tenant", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range page {
		if row.ID == "a1" && (row.Store != "disk2" || row.DeletedBy != "retention") || row.ID == "plain" && row.Store != "" {
			t.Fatal(row)
		}
	}
	v := f.stores()
	if u := v.Stores[1].Users; v.Stores[1].Backups != 3 || len(u) != 1 || u[0].Tenant != "tenant" || u[0].Backups != 3 || u[0].Last == 0 || !v.Valid() {
		t.Fatal(v.Stores[1])
	}
	// In use: the store cannot be removed.
	f.apply("remove-used", RemoveBackupStoreAction, 1, BackupStoreSelection{Node: "node-a", Name: "disk2"}, state.BackupStoreInUse)
	// A tenant the store no longer allows cannot back up there.
	f.apply("close", SetBackupStoreAction, 1, BackupStoreSet{Node: "node-a", Name: "disk2", RemoveTenants: []string{"tenant"}}, state.Applied)
	f.beginIn("a4", "disk2", state.Forbidden)
}

func backupCatalog(t *testing.T, f *backupCoreFixture) access.Catalog {
	t.Helper()
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
