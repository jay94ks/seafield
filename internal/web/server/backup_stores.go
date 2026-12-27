// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Backup stores ("백업 저장소", devel/design/backup-stores.md): the named
// places Volume backups are kept. 0.1.0 has the kind node-path only (a
// directory on one node, NODE/default being the node's built-in one); s3
// is listed as coming in 0.1.1. Changes are the signed add-/set-/remove-
// backup-store, Expected = the book revision, system admin.

type backupStoreKindView struct {
	Kind      string `json:"kind"`
	Available bool   `json:"available"`
	Since     string `json:"since,omitempty"`
}

// backupStoreKinds: what the add dialog offers; s3 is shown, not usable.
var backupStoreKinds = []backupStoreKindView{{Kind: control.BackupStoreNodePath, Available: true}, {Kind: "s3", Available: false, Since: "0.1.1"}}

type backupStoreView struct {
	ID         string   `json:"id"`
	Node       string   `json:"node"`
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Path       string   `json:"path,omitempty"`
	Default    bool     `json:"default"`
	Recorded   bool     `json:"recorded"`
	AllTenants bool     `json:"allTenants"`
	Tenants    []string `json:"tenants"`
	Keep       uint32   `json:"keep"`
	Backups    uint32   `json:"backups"`
	Bytes      uint64   `json:"bytes"`
	Revision   uint64   `json:"revision"`
	// Users: the data stores whose backups still keep files here (system
	// admin read only), each with its backup count, bytes and newest begin.
	Users []backupStoreUserView `json:"users"`
}

type backupStoreUserView struct {
	Tenant  string `json:"tenant"`
	App     string `json:"app"`
	Volume  string `json:"volume"`
	Backups uint32 `json:"backups"`
	Bytes   uint64 `json:"bytes"`
	Last    int64  `json:"last"`
}

type backupStoresView struct {
	Revision uint64                `json:"revision"`
	Admin    bool                  `json:"admin"`
	Kinds    []backupStoreKindView `json:"kinds"`
	Stores   []backupStoreView     `json:"stores"`
}

func newBackupStoresView(v control.BackupStoresView) backupStoresView {
	out := backupStoresView{Revision: v.Revision, Admin: v.Admin, Kinds: backupStoreKinds, Stores: []backupStoreView{}}
	for _, x := range v.Stores {
		tenants := x.Tenants
		if tenants == nil {
			tenants = []string{}
		}
		users := []backupStoreUserView{}
		for _, u := range x.Users {
			users = append(users, backupStoreUserView{Tenant: u.Tenant, App: u.App, Volume: u.Volume, Backups: u.Backups, Bytes: u.Bytes, Last: u.Last})
		}
		out.Stores = append(out.Stores, backupStoreView{Users: users, ID: x.ID(), Node: x.Node, Name: x.Name, Kind: x.Kind, Path: x.Path, Default: x.Default, Recorded: x.Recorded, AllTenants: x.AllTenants, Tenants: tenants, Keep: x.Keep, Backups: x.Backups, Bytes: x.Bytes, Revision: x.Revision})
	}
	return out
}

// GET /backup-stores[?tenant=T] → backup-stores. Without tenant a system
// admin reads every store with its path and use; with tenant, a Volume
// manager of T reads the stores T may choose (no path, tenants or use).
func (s *Server) handleBackupStores(w http.ResponseWriter, r *http.Request, ws *webSession) {
	q := control.BackupStoresQuery{Tenant: r.URL.Query().Get("tenant")}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (backupStoresView, error) {
		v, err := c.BackupStores(ctx, q)
		if err != nil {
			return backupStoresView{}, err
		}
		return newBackupStoresView(v), nil
	})
}

type backupStoreAddReq struct {
	Kind       string   `json:"kind"`
	Node       string   `json:"node"`
	Name       string   `json:"name"`
	Path       string   `json:"path"`
	AllTenants bool     `json:"allTenants,omitempty"`
	Tenants    []string `json:"tenants,omitempty"`
	Keep       uint32   `json:"keep,omitempty"`
}

type backupStoreSetReq struct {
	Node          string   `json:"node"`
	Name          string   `json:"name"`
	AllTenants    *bool    `json:"allTenants,omitempty"`
	AddTenants    []string `json:"addTenants,omitempty"`
	RemoveTenants []string `json:"removeTenants,omitempty"`
	Keep          *uint32  `json:"keep,omitempty"`
}

type backupStoreRef struct {
	Node string `json:"node"`
	Name string `json:"name"`
}

func sortedUnique(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

// POST /backup-stores {opId, revision, add? | set? | remove?} → one of
// add-backup-store, set-backup-store, remove-backup-store; Expected =
// revision. add.kind is node-path ("s3" is 422 kind-unavailable until
// 0.1.1); set changes only the fields given; a node's default store can be
// set, never removed. Refusals: BACKUP_STORE_PATH_RESERVED (path in a
// system directory, sfcd's state or a storage path of that node) and
// BACKUP_STORE_IN_USE (a backup still keeps files there).
func (s *Server) handleBackupStoreChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		OpID     string             `json:"opId"`
		Revision uint64             `json:"revision"`
		Add      *backupStoreAddReq `json:"add,omitempty"`
		Set      *backupStoreSetReq `json:"set,omitempty"`
		Remove   *backupStoreRef    `json:"remove,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	s.sharedCreate(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		n := 0
		for _, given := range []bool{req.Add != nil, req.Set != nil, req.Remove != nil} {
			if given {
				n++
			}
		}
		if n != 1 {
			return "", nil, 0, "", invalid("exactly one of add, set, remove")
		}
		switch {
		case req.Add != nil:
			a := req.Add
			if a.Kind == "s3" {
				return "", nil, 0, "", invalidCode("kind-unavailable", "s3 backup stores come in 0.1.1")
			}
			if a.Kind != control.BackupStoreNodePath || !nodeRef(a.Node) || !storageIDRE.MatchString(a.Name) || a.Name == control.DefaultBackupStore {
				return "", nil, 0, "", invalid("add: kind node-path, node and a name other than default")
			}
			if !control.ValidBackupStorePath(a.Path) {
				return "", nil, 0, "", invalid("path: an absolute directory such as /mnt/disk2/backups")
			}
			if a.AllTenants && len(a.Tenants) != 0 || a.Keep > control.MaxBackupStoreKeep {
				return "", nil, 0, "", invalid("allTenants or tenants, not both; keep at most 256")
			}
			q := control.BackupStoreAdd{Kind: a.Kind, Node: a.Node, Name: a.Name, Path: a.Path, AllTenants: a.AllTenants, Tenants: sortedUnique(a.Tenants), Keep: a.Keep}
			return sfc.ActionAddBackupStore, q, req.Revision, "backup-store/" + a.Node + "/" + a.Name, nil
		case req.Set != nil:
			x := req.Set
			if !nodeRef(x.Node) || !storageIDRE.MatchString(x.Name) || x.AllTenants == nil && len(x.AddTenants) == 0 && len(x.RemoveTenants) == 0 && x.Keep == nil || x.Keep != nil && *x.Keep > control.MaxBackupStoreKeep {
				return "", nil, 0, "", invalid("set: node, name and at least one of allTenants, addTenants, removeTenants, keep (at most 256)")
			}
			q := control.BackupStoreSet{Node: x.Node, Name: x.Name, AllTenants: x.AllTenants, AddTenants: sortedUnique(x.AddTenants), RemoveTenants: sortedUnique(x.RemoveTenants), Keep: x.Keep}
			return sfc.ActionSetBackupStore, q, req.Revision, "backup-store/" + x.Node + "/" + x.Name, nil
		default:
			x := req.Remove
			if !nodeRef(x.Node) || !storageIDRE.MatchString(x.Name) || x.Name == control.DefaultBackupStore {
				return "", nil, 0, "", invalid("remove: node and a name other than default")
			}
			return sfc.ActionRemoveBackupStore, control.BackupStoreSelection{Node: x.Node, Name: x.Name}, req.Revision, "backup-store/" + x.Node + "/" + x.Name, nil
		}
	})
}

// backupStoresBase is the ops base of the backup store actions: the book
// revision (system admin).
func backupStoresBase(ctx context.Context, c sfc.Conn, _ basePayload) (opBase, error) {
	v, err := c.BackupStores(ctx, control.BackupStoresQuery{})
	if err != nil {
		return opBase{}, err
	}
	return opBase{Expected: v.Revision, Found: true, Current: newBackupStoresView(v)}, nil
}

// nodeRef reports whether s can name a server: its id or its name.
func nodeRef(s string) bool { return nodeid.Text(s) || storageIDRE.MatchString(s) }
