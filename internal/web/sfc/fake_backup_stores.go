// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// BackupStores: the stores a system admin manages, or with Tenant the ones
// that tenant may choose (no paths). Each member has NODE/default.
func (c *fakeConn) BackupStores(ctx context.Context, q control.BackupStoresQuery) (control.BackupStoresView, error) {
	const m = "backup-stores"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return control.BackupStoresView{}, err
	}
	defer c.unlock()
	w := c.f.w
	if q.Tenant == "" && !w.admin(user) || q.Tenant != "" && !w.canManage(user, q.Tenant) {
		return control.BackupStoresView{}, fail(m, CodeDenied, "")
	}
	out := control.BackupStoresView{Schema: 1, Revision: w.backupStores.Revision, Admin: q.Tenant == "", Stores: []control.BackupStoreView{}}
	for _, x := range w.allBackupStores() {
		recorded := slices.ContainsFunc(w.backupStores.Stores, func(y control.BackupStore) bool { return y.ID() == x.ID() })
		if q.Tenant != "" {
			if !x.Allows(q.Tenant) {
				continue
			}
			x.Path, x.Tenants, x.AllTenants = "", nil, false
		}
		v := control.BackupStoreView{BackupStore: x, Default: x.Name == control.DefaultBackupStore, Recorded: recorded}
		if q.Tenant == "" {
			w.backupStoreUse(&v)
		}
		out.Stores = append(out.Stores, v)
	}
	return out, nil
}

func (w *world) allBackupStores() []control.BackupStore {
	var out []control.BackupStore
	for _, x := range w.backupStores.Stores {
		x.Tenants = slices.Clone(x.Tenants)
		out = append(out, x)
	}
	for _, m := range w.members {
		if !slices.ContainsFunc(out, func(x control.BackupStore) bool { return x.Node == m.ID && x.Name == control.DefaultBackupStore }) {
			out = append(out, control.BackupStore{Kind: control.BackupStoreNodePath, Node: m.ID, Name: control.DefaultBackupStore, AllTenants: true})
		}
	}
	slices.SortFunc(out, func(x, y control.BackupStore) int { return strings.Compare(x.ID(), y.ID()) })
	return out
}

// applyBackupStores models the backup-stores reducer: system admin, the
// book revision, a known node, unique names, the default never removed.
func (c *fakeConn) applyBackupStores(op UserOperation, actor string) error {
	w := c.f.w
	if !w.admin(actor) {
		return errForbidden
	}
	if op.Change.Expected != w.backupStores.Revision {
		return errCAS
	}
	b := w.backupStores
	b.Stores = slices.Clone(b.Stores)
	next := b.Revision + 1
	find := func(node, name string) (control.BackupStore, int) {
		for i, x := range w.allBackupStores() {
			if x.Node == node && x.Name == name {
				return x, i
			}
		}
		return control.BackupStore{}, -1
	}
	drop := func(node, name string) {
		b.Stores = slices.DeleteFunc(b.Stores, func(x control.BackupStore) bool { return x.Node == node && x.Name == name })
	}
	switch op.Change.Action {
	case ActionAddBackupStore:
		var q control.BackupStoreAdd
		if decodePayload(op.Change.Payload, &q) != nil || q.Kind != control.BackupStoreNodePath || q.Name == control.DefaultBackupStore || !control.ValidBackupStorePath(q.Path) {
			return errors.New("payload")
		}
		if _, i := find(q.Node, q.Name); i >= 0 || !w.knownNode(q.Node) {
			return errCAS
		}
		if control.BackupStorePathReserved(q.Path, nil) {
			return errors.New("BACKUP_STORE_PATH_RESERVED")
		}
		b.Stores = append(b.Stores, control.BackupStore{Kind: q.Kind, Node: q.Node, Name: q.Name, Path: q.Path, AllTenants: q.AllTenants, Tenants: slices.Clone(q.Tenants), Keep: q.Keep, Revision: next})
	case ActionSetBackupStore:
		var q control.BackupStoreSet
		if decodePayload(op.Change.Payload, &q) != nil {
			return errors.New("payload")
		}
		x, i := find(q.Node, q.Name)
		if i < 0 {
			return errCAS
		}
		if q.AllTenants != nil {
			x.AllTenants = *q.AllTenants
			if x.AllTenants {
				x.Tenants = nil
			}
		}
		x.Tenants = slices.DeleteFunc(x.Tenants, func(t string) bool { return slices.Contains(q.RemoveTenants, t) })
		x.Tenants = append(x.Tenants, q.AddTenants...)
		slices.Sort(x.Tenants)
		if q.Keep != nil {
			x.Keep = *q.Keep
		}
		x.Revision = next
		drop(q.Node, q.Name)
		b.Stores = append(b.Stores, x)
	case ActionRemoveBackupStore:
		var q control.BackupStoreSelection
		if decodePayload(op.Change.Payload, &q) != nil || q.Name == control.DefaultBackupStore {
			return errors.New("payload")
		}
		if _, i := find(q.Node, q.Name); i < 0 {
			return errCAS
		}
		drop(q.Node, q.Name)
	}
	slices.SortFunc(b.Stores, func(x, y control.BackupStore) int { return strings.Compare(x.ID(), y.ID()) })
	b.Revision = next
	w.backupStores = b
	return nil
}

// backupStoreUse fills a store's use from the fake backup rows that still
// keep files there (Reserved..Deleting), as ReadBackupStores does.
func (w *world) backupStoreUse(v *control.BackupStoreView) {
	for _, b := range w.backups {
		store := cmp.Or(b.Store, control.DefaultBackupStore)
		if b.Node != v.Node || store != v.Name || b.Phase == "Deleted" || b.Phase == "Cancelled" || b.Phase == "Failed" {
			continue
		}
		var bytes uint64
		if b.Receipt != nil {
			bytes = b.Receipt.Bytes
		}
		v.Backups++
		v.Bytes += bytes
		i := slices.IndexFunc(v.Users, func(u control.BackupStoreUser) bool {
			return u.Tenant == b.Scope.Tenant && u.App == b.Scope.App && u.Volume == b.Scope.ID
		})
		if i < 0 {
			v.Users = append(v.Users, control.BackupStoreUser{Tenant: b.Scope.Tenant, App: b.Scope.App, Volume: b.Scope.ID})
			i = len(v.Users) - 1
		}
		v.Users[i].Backups++
		v.Users[i].Bytes += bytes
		v.Users[i].Last = max(v.Users[i].Last, b.CreatedAt)
	}
}
