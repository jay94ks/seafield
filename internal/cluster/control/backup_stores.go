// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// BackupStoresKey is the backup-stores book: the named places a Volume
// backup is kept (devel/design/backup-stores.md). 0.1.0 has one kind,
// node-path: a directory on one node. Every node has the store
// "NODE/default", its built-in backup directory, without a record; the
// book records it only once its settings change.
const BackupStoresKey = "control/backup-stores"

// Backup store actions. Payloads BackupStoreAdd, BackupStoreSet and
// BackupStoreSelection; Change.Expected is the book revision. X10: an
// entry with one of them names storage-backup-stores-v1 (commandFeatures);
// the reducer refuses the book without it, as a build without the book did.
const (
	AddBackupStoreAction    = "add-backup-store"
	SetBackupStoreAction    = "set-backup-store"
	RemoveBackupStoreAction = "remove-backup-store"
)

var backupStoreActions = []string{AddBackupStoreAction, RemoveBackupStoreAction, SetBackupStoreAction, AdoptBackupStoreAction}

const (
	// BackupStoreNodePath is the only 0.1.0 kind. "s3" comes in 0.1.1.
	BackupStoreNodePath = "node-path"
	// DefaultBackupStore is every node's built-in store.
	DefaultBackupStore = "default"
	// MaxBackupStores counts recorded stores (defaults that changed included).
	MaxBackupStores = 256
	// MaxBackupStoreKeep is the largest per-Volume retention count.
	MaxBackupStoreKeep = maxVolumeBackups
	// MaxBackupStoreTenants bounds one store's tenant list.
	MaxBackupStoreTenants = 256
)

// BackupStore is one store. Path is empty for a node's default store (the
// node's built-in backup directory) and never changes after add.
type BackupStore struct {
	Kind       string
	Node, Name string
	Path       string   `json:",omitempty"`
	AllTenants bool     `json:",omitempty"`
	Tenants    []string `json:",omitempty"`
	// Keep is how many Ready backups of one Volume the store keeps; a new
	// Ready backup past it deletes the oldest (retention). 0 keeps all.
	Keep     uint32 `json:",omitempty"`
	Revision uint64
	// Adopted is the export item the store was made from.
	Adopted *settingProvenance `json:",omitempty"`
}

// Ref names the store as a backup binding records it.
func (b BackupStore) Ref() BackupStoreRef {
	return BackupStoreRef{Node: b.Node, Name: b.Name, Path: b.Path}
}

// ID is the written name, "NODE/NAME".
func (b BackupStore) ID() string { return b.Node + "/" + b.Name }

// Allows reports whether tenant may keep backups in the store.
func (b BackupStore) Allows(tenant string) bool {
	return b.AllTenants || slices.Contains(b.Tenants, tenant)
}

// BackupStoreRef is the store a backup binding names; a nil one is the
// owner node's default store.
type BackupStoreRef struct {
	Node, Name string
	Path       string `json:",omitempty"`
}

// BackupStoreAdd adds a node-path store. Tenants empty and AllTenants false
// is a store nobody may use yet.
type BackupStoreAdd struct {
	Kind       string
	Node, Name string
	Path       string
	AllTenants bool     `json:",omitempty"`
	Tenants    []string `json:",omitempty"`
	Keep       uint32   `json:",omitempty"`
}

// BackupStoreSet changes a store's tenants and retention as a delta: only
// the fields given change.
type BackupStoreSet struct {
	Node, Name    string
	AllTenants    *bool    `json:",omitempty"`
	AddTenants    []string `json:",omitempty"`
	RemoveTenants []string `json:",omitempty"`
	Keep          *uint32  `json:",omitempty"`
}

// BackupStoreSelection names one store.
type BackupStoreSelection struct {
	Node, Name string
}

// BackupStoreChange is the last committed change, kept for its event.
type BackupStoreChange struct {
	Origin   UserOperation
	From, To uint64
	Node     string
	Name     string
}

type backupStoresCheckpoint struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Stores   []BackupStore
	Last     BackupStoreChange
}

// BackupStores is the committed book: the recorded stores, sorted by ID.
type BackupStores struct {
	Revision uint64
	Stores   []BackupStore
}

// Store is the recorded store node/name, or the node's default as derived.
func (b BackupStores) Store(members membership.Directory, node, name string) (BackupStore, bool) {
	for _, x := range b.Stores {
		if x.Node == node && x.Name == name {
			return ownBackupStore(x), true
		}
	}
	if name == DefaultBackupStore {
		if e, ok := members.Entry(node); ok && membership.FullMember(e) {
			return defaultBackupStore(node), true
		}
	}
	return BackupStore{}, false
}

// recorded reports whether node/name has a record (a default that changed).
func (b BackupStores) recorded(node, name string) bool {
	return slices.ContainsFunc(b.Stores, func(x BackupStore) bool { return x.Node == node && x.Name == name })
}

// All is every store: the recorded ones and each full member's default.
func (b BackupStores) All(members membership.Directory) []BackupStore {
	out := make([]BackupStore, 0, len(b.Stores)+len(members.Entries))
	for _, x := range b.Stores {
		out = append(out, ownBackupStore(x))
	}
	for _, e := range members.Entries {
		if membership.FullMember(e) && !b.recorded(e.Peer.ID, DefaultBackupStore) {
			out = append(out, defaultBackupStore(e.Peer.ID))
		}
	}
	slices.SortFunc(out, func(x, y BackupStore) int { return strings.Compare(x.ID(), y.ID()) })
	return out
}

func defaultBackupStore(node string) BackupStore {
	return BackupStore{Kind: BackupStoreNodePath, Node: node, Name: DefaultBackupStore, AllTenants: true}
}

func ownBackupStore(b BackupStore) BackupStore {
	b.Tenants = slices.Clone(b.Tenants)
	return b
}

// backupStoreReservedPaths are where sfcd and the system keep their own
// files; a store may not be at or under one. The node also refuses its own
// state directory and storage roots when it first writes there.
var backupStoreReservedPaths = []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib64", "/proc", "/run", "/sbin", "/sys", "/usr", "/var/lib/sfc", "/var/lib/sfc-storage", "/var/run"}

func backupStorePathWithin(parent, child string) bool {
	return child == parent || strings.HasPrefix(child, parent+"/")
}

// ValidBackupStorePath is the shape a node-path store's path must have.
func ValidBackupStorePath(p string) bool {
	if nodestorage.DiskPath(p) {
		return len(p) <= 1024
	}
	return len(p) > 1 && len(p) <= 1024 && strings.HasPrefix(p, "/") && path.Clean(p) == p && !strings.ContainsAny(p, "\x00\r\n")
}

// BackupStorePathReserved reports whether p is at or under a system
// directory or one of node's storage roots.
func BackupStorePathReserved(p string, roots []string) bool {
	for _, r := range append(slices.Clone(backupStoreReservedPaths), roots...) {
		if backupStorePathWithin(r, p) || backupStorePathWithin(p, r) && r != "/" {
			return true
		}
	}
	return false
}

func validBackupStoreName(name string) bool {
	return lifecycle.ValidID(name) && len(name) <= 63
}

func validBackupStoreTenants(list []string) bool {
	if len(list) > MaxBackupStoreTenants {
		return false
	}
	for i, t := range list {
		if !lifecycle.ValidID(t) || i > 0 && list[i-1] >= t {
			return false
		}
	}
	return true
}

func validBackupStore(b BackupStore) bool {
	if b.Kind != BackupStoreNodePath || !lifecycle.ValidID(b.Node) || !validBackupStoreName(b.Name) || b.Revision == 0 || b.Keep > MaxBackupStoreKeep || !validBackupStoreTenants(b.Tenants) || b.AllTenants && len(b.Tenants) != 0 {
		return false
	}
	if b.Name == DefaultBackupStore {
		return b.Path == ""
	}
	return ValidBackupStorePath(b.Path)
}

// BackupStores reads the committed book; before its first change it is empty.
func (p Policy) BackupStores(s state.State) (BackupStores, error) {
	b, _, err := p.backupStores(s)
	return b, err
}

func (p Policy) backupStores(s state.State) (BackupStores, BackupStoreChange, error) {
	raw, revision, err := readCheckpoint(s, BackupStoresKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return BackupStores{}, BackupStoreChange{}, err
	}
	if raw == nil {
		return BackupStores{Stores: []BackupStore{}}, BackupStoreChange{}, nil
	}
	var disk backupStoresCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision || disk.Last.To != revision || disk.Last.From+1 != revision || len(disk.Stores) > MaxBackupStores || disk.Last.Origin.VerifyOriginal(p.Cluster) != nil || !slices.Contains(backupStoreActions, disk.Last.Origin.Change.Action) || disk.Last.Origin.Change.Action != AdoptBackupStoreAction && disk.Last.Origin.Change.Expected != disk.Last.From {
		return BackupStores{}, BackupStoreChange{}, ErrCatalog
	}
	for i, x := range disk.Stores {
		if !validBackupStore(x) || x.Revision > revision || i > 0 && disk.Stores[i-1].ID() >= x.ID() {
			return BackupStores{}, BackupStoreChange{}, ErrCatalog
		}
	}
	if disk.Stores == nil {
		disk.Stores = []BackupStore{}
	}
	return BackupStores{Revision: disk.Revision, Stores: disk.Stores}, disk.Last, nil
}

// backupStoreUsed reports whether a backup that is not finished with its
// files still names the store (Reserved through Deleting).
func backupStoreUsed(v Volumes, node, name string) bool {
	for _, j := range v.backups {
		if j.Phase == "Deleted" || j.Phase == "Cancelled" || j.Phase == "Failed" {
			continue
		}
		if backupStoreOf(j.Binding) == [2]string{node, name} {
			return true
		}
	}
	return false
}

// backupStoreOf is the node and store name a backup is kept in.
func backupStoreOf(b VolumeBackupBinding) [2]string {
	if b.Store == nil {
		return [2]string{b.Source.Spec.Node, DefaultBackupStore}
	}
	return [2]string{b.Store.Node, b.Store.Name}
}

// checkNewBackupStore is what a store has to satisfy to be added.
func (p Policy) checkNewBackupStore(s state.State, cmd state.Command, users access.Catalog, members membership.Directory, book BackupStores, q BackupStoreAdd) (map[string][]byte, state.Code) {
	if q.Kind != BackupStoreNodePath || !lifecycle.ValidID(q.Node) || !validBackupStoreName(q.Name) || q.Name == DefaultBackupStore || !ValidBackupStorePath(q.Path) || nodestorage.DiskPath(q.Path) && !cmd.Uses(buildinfo.From(buildinfo.StorageDiskNamesV1)) || q.Keep > MaxBackupStoreKeep || !validBackupStoreTenants(q.Tenants) || q.AllTenants && len(q.Tenants) != 0 {
		return nil, state.Invalid
	}
	if e, ok := members.Entry(q.Node); !ok || !membership.FullMember(e) {
		return state.Refuse("the node is not a full member")
	}
	if _, ok := book.Store(members, q.Node, q.Name); ok || len(book.Stores) >= MaxBackupStores {
		return state.Refuse("the store exists or the stores are full")
	}
	for _, t := range q.Tenants {
		if _, ok := users.Tenant(t); !ok {
			return state.Refuse("a listed tenant does not exist")
		}
	}
	roots, err := p.NodeStorage(s)
	if err != nil {
		return nil, state.Invalid
	}
	var paths []string
	for _, r := range roots.Roots() {
		if r.Definition.Node == q.Node {
			paths = append(paths, r.Definition.Path)
		}
	}
	for _, x := range book.Stores {
		if x.Node == q.Node && x.Path != "" {
			paths = append(paths, x.Path)
		}
	}
	if BackupStorePathReserved(q.Path, paths) {
		return nil, state.BackupStorePathReserved
	}
	return nil, state.Applied
}

func (p Policy) reduceBackupStores(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	// A window on this key is the storage module's (Policy.Reduce's
	// fallthrough).
	if cmd.Kind == state.ModuleWindow {
		return p.reduceStorage(s, cmd)
	}
	if cmd.Kind != state.Module || cmd.Key != BackupStoresKey {
		return nil, state.Invalid
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || !slices.Contains(backupStoreActions, op.Change.Action) || p.authorizeChange(s, users, op) != nil {
		return nil, state.Forbidden
	}
	book, _, err := p.backupStores(s)
	if err != nil {
		return nil, state.Invalid
	}
	members, err := p.Members(s)
	if err != nil {
		return nil, state.Invalid
	}
	if op.Change.Action != AdoptBackupStoreAction && op.Change.Expected != book.Revision || book.Revision == ^uint64(0) {
		return nil, state.ConditionFailed
	}
	next := book.Revision + 1
	var node, name string
	switch op.Change.Action {
	case AddBackupStoreAction:
		var q BackupStoreAdd
		if canonical(op.Change.Payload, &q) != nil || q.Kind != BackupStoreNodePath || !lifecycle.ValidID(q.Node) || !validBackupStoreName(q.Name) || q.Name == DefaultBackupStore || !ValidBackupStorePath(q.Path) || nodestorage.DiskPath(q.Path) && !cmd.Uses(buildinfo.From(buildinfo.StorageDiskNamesV1)) || q.Keep > MaxBackupStoreKeep || !validBackupStoreTenants(q.Tenants) || q.AllTenants && len(q.Tenants) != 0 {
			return nil, state.Invalid
		}
		if w, code := p.checkNewBackupStore(s, cmd, users, members, book, q); code != state.Applied {
			return w, code
		}
		book.Stores = append(book.Stores, BackupStore{Kind: q.Kind, Node: q.Node, Name: q.Name, Path: q.Path, AllTenants: q.AllTenants, Tenants: slices.Clone(q.Tenants), Keep: q.Keep, Revision: next})
		node, name = q.Node, q.Name
	case AdoptBackupStoreAction:
		var w map[string][]byte
		var code state.Code
		if node, name, w, code = p.adoptBackupStore(s, cmd, users, members, &book, op, next); code != state.Applied {
			return w, code
		}
	case SetBackupStoreAction:
		var q BackupStoreSet
		if canonical(op.Change.Payload, &q) != nil || !lifecycle.ValidID(q.Node) || !validBackupStoreName(q.Name) || q.AllTenants == nil && len(q.AddTenants) == 0 && len(q.RemoveTenants) == 0 && q.Keep == nil || !validBackupStoreTenants(q.AddTenants) || !validBackupStoreTenants(q.RemoveTenants) || q.Keep != nil && *q.Keep > MaxBackupStoreKeep {
			return nil, state.Invalid
		}
		x, ok := book.Store(members, q.Node, q.Name)
		if !ok {
			return state.Refuse("no backup store of that name")
		}
		if q.AllTenants != nil {
			x.AllTenants = *q.AllTenants
			if x.AllTenants {
				x.Tenants = nil
			}
		}
		for _, t := range q.RemoveTenants {
			i := slices.Index(x.Tenants, t)
			if i < 0 {
				return state.Refuse("a removed tenant is not on the store")
			}
			x.Tenants = slices.Delete(x.Tenants, i, i+1)
		}
		for _, t := range q.AddTenants {
			if _, ok := users.Tenant(t); !ok || slices.Contains(x.Tenants, t) || x.AllTenants {
				return state.Refuse("an added tenant does not exist, is already listed, or the store allows all tenants")
			}
			x.Tenants = append(x.Tenants, t)
		}
		slices.Sort(x.Tenants)
		if len(x.Tenants) == 0 {
			x.Tenants = nil
		}
		if q.Keep != nil {
			x.Keep = *q.Keep
		}
		x.Revision = next
		if !validBackupStore(x) {
			return nil, state.Invalid
		}
		if !book.recorded(x.Node, x.Name) && len(book.Stores) >= MaxBackupStores {
			return state.Refuse("the backup stores are full")
		}
		book.Stores = slices.DeleteFunc(book.Stores, func(y BackupStore) bool { return y.Node == x.Node && y.Name == x.Name })
		book.Stores = append(book.Stores, x)
		node, name = q.Node, q.Name
	case RemoveBackupStoreAction:
		var q BackupStoreSelection
		if canonical(op.Change.Payload, &q) != nil || !lifecycle.ValidID(q.Node) || !validBackupStoreName(q.Name) || q.Name == DefaultBackupStore {
			return nil, state.Invalid
		}
		if !book.recorded(q.Node, q.Name) {
			return state.Refuse("the backup store is not recorded")
		}
		v, err := p.Volumes(s)
		if err != nil {
			return nil, state.Invalid
		}
		if backupStoreUsed(v, q.Node, q.Name) {
			return nil, state.BackupStoreInUse
		}
		book.Stores = slices.DeleteFunc(book.Stores, func(y BackupStore) bool { return y.Node == q.Node && y.Name == q.Name })
		node, name = q.Node, q.Name
	}
	slices.SortFunc(book.Stores, func(x, y BackupStore) int { return strings.Compare(x.ID(), y.ID()) })
	raw, err := json.Marshal(backupStoresCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: next, Stores: book.Stores, Last: BackupStoreChange{Origin: op, From: book.Revision, To: next, Node: node, Name: name}})
	if err != nil || len(raw) > 1<<20 {
		return state.Refuse("the backup stores are too large")
	}
	return writeCheckpoint(s, BackupStoresKey, p.Cluster, p.TrustRoot, next, raw)
}

// backupStoresTenantGone drops tenants the catalog no longer holds from the
// recorded stores' lists, in the same catalog command.
func backupStoresTenantGone(p Policy, s state.State, c access.Catalog) (map[string][]byte, state.Code) {
	book, last, err := p.backupStores(s)
	if err != nil {
		return nil, state.Invalid
	}
	changed := false
	for i, x := range book.Stores {
		kept := slices.DeleteFunc(slices.Clone(x.Tenants), func(t string) bool { _, ok := c.Tenant(t); return !ok })
		if len(kept) != len(x.Tenants) {
			if len(kept) == 0 {
				kept = nil
			}
			book.Stores[i].Tenants = kept
			changed = true
		}
	}
	if !changed {
		return nil, state.Applied
	}
	// The book keeps its revision and last change: only the tenant lists
	// lose names that no longer exist, as the other per-tenant books do.
	raw, err := json.Marshal(backupStoresCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: book.Revision, Stores: book.Stores, Last: last})
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, BackupStoresKey, p.Cluster, p.TrustRoot, book.Revision, raw)
}

// backupStoresBook is the BackupStoresKey Raft book (see book.go).
var backupStoresBook = Book{
	Key:        BackupStoresKey,
	Actions:    backupStoreActions,
	Reduce:     Policy.reduceBackupStores,
	Authorize:  authorizeSystemCluster,
	Events:     rootEvents(backupStoresEvents),
	TenantGone: backupStoresTenantGone,
}

func backupStoresEvents(p Policy, before, after state.State, emit eventEmitter) error {
	old, _, err := p.backupStores(before)
	if err != nil {
		return err
	}
	next, last, err := p.backupStores(after)
	if err != nil || next.Revision == old.Revision {
		return err
	}
	change := map[string]string{AddBackupStoreAction: "added", SetBackupStoreAction: "changed", RemoveBackupStoreAction: "removed"}[last.Origin.Change.Action]
	if last.Origin.Change.Action == AdoptBackupStoreAction {
		change = "added"
		switch {
		case !next.recorded(last.Node, last.Name):
			change = "removed"
		case old.recorded(last.Node, last.Name):
			change = "changed"
		}
	}
	detail := eventlog.Detail{Operation: last.Origin.RequestID, FromVersion: last.From, ToVersion: last.To, Resource: last.Name, State: change}
	eventReason(&detail, last.Origin)
	emit("backup-stores-changed", "cluster", eventlog.Target{Node: last.Node}, detail)
	return nil
}

// BackupStoresQuery reads the backup stores. A system administrator reads
// every store with its path and use; with Tenant, a user who manages that
// tenant's Volumes reads the stores the tenant may choose (no path).
type BackupStoresQuery struct {
	Tenant string `json:",omitempty"`
}

// BackupStoreView is one store as read. Recorded is false for a default
// store whose settings never changed. Backups and Bytes count the backups
// that still keep files there (Reserved through Deleting), for an
// administrator only.
type BackupStoreView struct {
	BackupStore
	Default  bool
	Recorded bool
	Backups  uint32 `json:",omitempty"`
	Bytes    uint64 `json:",omitempty"`
	// Users (system admin read only): the Volumes whose backups still
	// keep files here, by tenant, app and Volume ID.
	Users []BackupStoreUser `json:",omitempty"`
}

// BackupStoreUser is one Volume's backups in a store: how many still keep
// files there (Reserved..Deleting), their bytes, and when the newest was
// begun (unix seconds).
type BackupStoreUser struct {
	Tenant, App, Volume string
	Backups             uint32
	Bytes               uint64
	Last                int64
}

// BackupStoresView is the backup-stores read.
type BackupStoresView struct {
	Schema   uint8
	Revision uint64
	Admin    bool
	Stores   []BackupStoreView
}

func (v BackupStoresView) Valid() bool {
	if v.Schema != 1 || v.Stores == nil || len(v.Stores) > MaxBackupStores+4096 {
		return false
	}
	for i, x := range v.Stores {
		if x.Kind != BackupStoreNodePath || !lifecycle.ValidID(x.Node) || !validBackupStoreName(x.Name) || x.Default != (x.Name == DefaultBackupStore) || i > 0 && v.Stores[i-1].ID() >= x.ID() || !v.Admin && x.Path != "" {
			return false
		}
		if !v.Admin && len(x.Users) != 0 {
			return false
		}
	}
	return true
}

// ReadBackupStores is the backup-stores read for session (BackupStoresQuery).
func (p Policy) ReadBackupStores(s state.State, session access.Session, at int64, q BackupStoresQuery) (BackupStoresView, error) {
	current, err := p.Current(s)
	if err != nil {
		return BackupStoresView{}, err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return BackupStoresView{}, err
	}
	admin := c.AuthorizeSession(session, p.Cluster, current.Issuer(session.Issuer), at, "", access.ManageCluster, "") == nil && c.SystemAllowed(session.User)
	if q.Tenant != "" && (!lifecycle.ValidID(q.Tenant) || c.AuthorizeSession(session, p.Cluster, current.Issuer(session.Issuer), at, q.Tenant, access.ManageVolumes, "") != nil) || q.Tenant == "" && !admin {
		return BackupStoresView{}, access.ErrDenied
	}
	book, err := current.BackupStores(s)
	if err != nil {
		return BackupStoresView{}, err
	}
	members, err := current.Members(s)
	if err != nil {
		return BackupStoresView{}, err
	}
	use := map[[2]string][2]uint64{}
	users := map[[2]string][]BackupStoreUser{}
	if q.Tenant == "" {
		v, err := current.Volumes(s)
		if err != nil {
			return BackupStoresView{}, err
		}
		for _, j := range v.backups {
			bytes, n := backupCharged(j)
			if n == 0 && j.Phase != "Deleting" {
				continue
			}
			k := backupStoreOf(j.Binding)
			u := use[k]
			use[k] = [2]uint64{u[0] + 1, u[1] + bytes}
			sc := j.Binding.Scope
			list := users[k]
			i := slices.IndexFunc(list, func(x BackupStoreUser) bool { return x.Tenant == sc.Tenant && x.App == sc.App && x.Volume == sc.ID })
			if i < 0 {
				list = append(list, BackupStoreUser{Tenant: sc.Tenant, App: sc.App, Volume: sc.ID})
				i = len(list) - 1
			}
			list[i].Backups++
			list[i].Bytes += bytes
			list[i].Last = max(list[i].Last, j.Binding.Origin.At)
			users[k] = list
		}
	}
	out := BackupStoresView{Schema: 1, Revision: book.Revision, Admin: q.Tenant == "", Stores: []BackupStoreView{}}
	for _, x := range book.All(members) {
		if q.Tenant != "" {
			if !x.Allows(q.Tenant) {
				continue
			}
			x.Path, x.Tenants, x.AllTenants = "", nil, false
		}
		k := [2]string{x.Node, x.Name}
		u := use[k]
		list := users[k]
		slices.SortFunc(list, func(a, b BackupStoreUser) int {
			return cmp.Or(cmp.Compare(a.Tenant, b.Tenant), cmp.Compare(a.App, b.App), cmp.Compare(a.Volume, b.Volume))
		})
		out.Stores = append(out.Stores, BackupStoreView{BackupStore: x, Default: x.Name == DefaultBackupStore, Recorded: book.recorded(x.Node, x.Name), Backups: uint32(u[0]), Bytes: u[1], Users: list})
	}
	return out, nil
}
