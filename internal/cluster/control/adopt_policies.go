// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// Adoption of the settings of an older cluster that are kept by node, account
// and tenant: backup stores, diagnostics read grants, image merging and the
// node shell policy. Every action takes exportbundle.Adoption, names servers
// by the names the export used (the adopted nodes give their IDs here), and
// keeps the provenance inside the book it writes. A second import replaces or
// takes back under adoptSettingCheck.
const (
	AdoptBackupStoreAction     = "adopt-backup-stores"
	AdoptDiagnosticsReadAction = "adopt-diagnostics-read"
	AdoptImageMergeAction      = "adopt-image-merge"
	AdoptNodeShellAction       = "adopt-node-shell"
)

// settingProvenance is the export item a setting was made from. Target is the
// setting's key in this cluster, Written the digest of what the adoption wrote.
type settingProvenance struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	Target       string `json:",omitempty"`
	Written      [32]byte
}

func writtenDigest(v any) [32]byte {
	raw, _ := json.Marshal(v)
	return sha256.Sum256(raw)
}

func (r *settingProvenance) record(changed bool) *adoptedSetting {
	return &adoptedSetting{ExportDigest: r.ExportDigest, OldRevision: r.OldRevision, Changed: changed}
}

func provenanceOf(a exportbundle.Adoption, target string, written any) settingProvenance {
	return settingProvenance{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Target: target, Written: writtenDigest(written)}
}

func refuseAdopt(code, reason string) (map[string][]byte, state.Code) {
	return state.RefuseCode(code, reason)
}

// adoptedNodeID is the ID here of the node the export calls name.
func (p Policy) adoptedNodeID(s state.State, name string) (string, bool) {
	nodes, err := p.AdoptedNodes(s)
	if err != nil {
		return "", false
	}
	item, ok := nodes[name]
	return item.NewID, ok
}

// BackupStoreAdoption is the Data of a "backup-stores" item. Node is the
// node's name in the old cluster.
type BackupStoreAdoption struct {
	Node, Name string
	Path       string   `json:",omitempty"`
	AllTenants bool     `json:",omitempty"`
	Tenants    []string `json:",omitempty"`
	Keep       uint32   `json:",omitempty"`
}

// backupStoreContent is a store without its provenance and revision, for the
// "changed since adopted" check.
func backupStoreContent(x BackupStore) BackupStore {
	x.Adopted, x.Revision = nil, 0
	return x
}

// adoptBackupStore applies one item to book, at revision next. A new store
// goes through the checks of add-backup-store; the node's default store takes
// the tenants and retention as set-backup-store would.
func (p Policy) adoptBackupStore(s state.State, cmd state.Command, users access.Catalog, members membership.Directory, book *BackupStores, op UserOperation, next uint64) (node, name string, writes map[string][]byte, code state.Code) {
	fail := func(writes map[string][]byte, code state.Code) (string, string, map[string][]byte, state.Code) {
		return "", "", writes, code
	}
	a, refused, code := adoptionOf(op.Change, "backup-stores")
	if code != state.Applied {
		return fail(refused, code)
	}
	var d BackupStoreAdoption
	if len(a.Data) != 0 {
		if !strictAdoptData(a.Data, &d) || a.OldID != d.Node+"/"+d.Name {
			return fail(refuseAdopt(AdoptDigestMismatch, "adopt backup-stores: the item's data is not the store "+a.OldID))
		}
	} else {
		d.Node, d.Name, _ = strings.Cut(a.OldID, "/")
	}
	id, ok := p.adoptedNodeID(s, d.Node)
	if !ok {
		return fail(refuseAdopt(AdoptCheckRefused, "adopt backup-stores: the node "+d.Node+" of "+a.OldID+" is not adopted yet"))
	}
	i := slices.IndexFunc(book.Stores, func(x BackupStore) bool { return x.Node == id && x.Name == d.Name })
	var rec *adoptedSetting
	if i >= 0 && book.Stores[i].Adopted != nil {
		x := book.Stores[i]
		rec = x.Adopted.record(writtenDigest(backupStoreContent(x)) != x.Adopted.Written)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the backup store "+a.OldID)
	switch {
	case verdict == settingRefused:
		return fail(w, code)
	case verdict == settingNew && i >= 0:
		return fail(refuseAdopt(AdoptExists, "adopt backup-stores: the store "+a.OldID+" already exists"))
	}
	if i >= 0 {
		// Replacing or taking back: the record goes first, and a store that
		// holds backups stays.
		if len(a.Data) == 0 || d.Path != book.Stores[i].Path {
			v, err := p.Volumes(s)
			if err != nil {
				return fail(nil, state.Invalid)
			}
			if backupStoreUsed(v, id, d.Name) {
				return fail(refuseAdopt(AdoptCheckRefused, "adopt backup-stores: the store "+a.OldID+" holds backups"))
			}
		}
		book.Stores = slices.Delete(book.Stores, i, i+1)
	}
	if len(a.Data) == 0 {
		return id, d.Name, nil, state.Applied
	}
	for _, t := range d.Tenants {
		if _, ok := users.Tenant(t); !ok {
			return fail(refuseAdopt(AdoptCheckRefused, "adopt backup-stores: the tenant "+t+" of "+a.OldID+" is not adopted yet"))
		}
	}
	x := BackupStore{Kind: BackupStoreNodePath, Node: id, Name: d.Name, Path: d.Path, AllTenants: d.AllTenants, Tenants: slices.Clone(d.Tenants), Keep: d.Keep, Revision: next}
	if d.Name != DefaultBackupStore {
		if w, code := p.checkNewBackupStore(s, cmd, users, members, *book, BackupStoreAdd{Kind: x.Kind, Node: id, Name: d.Name, Path: d.Path, AllTenants: d.AllTenants, Tenants: d.Tenants, Keep: d.Keep}); code != state.Applied {
			return fail(w, code)
		}
	} else if !validBackupStore(x) || len(book.Stores) >= MaxBackupStores {
		return fail(refuseAdopt(AdoptCheckRefused, "adopt backup-stores: the default store "+a.OldID+" does not fit this cluster's store rules"))
	}
	provenance := provenanceOf(a, "", backupStoreContent(x))
	x.Adopted = &provenance
	book.Stores = append(book.Stores, x)
	return id, d.Name, nil, state.Applied
}

// AdoptedBackupStores lists the stores registered from an export, by old ID.
func (p Policy) AdoptedBackupStores(s state.State) (map[string]AdoptedItem, error) {
	book, err := p.BackupStores(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, x := range book.Stores {
		if x.Adopted != nil {
			out[x.Adopted.OldID] = AdoptedItem{Digest: x.Adopted.ExportDigest, NewID: x.ID()}
		}
	}
	return out, nil
}

// DiagnosticsReadAdoption is the Data of a "diagnostics-read" item: one
// account and the servers, by name, it may read ("*" is every server).
type DiagnosticsReadAdoption struct {
	User  string
	Nodes []string
}

// adoptDiagnosticsRead gives the account the grant the item names, replaces it
// or takes it back.
func (p Policy) adoptDiagnosticsRead(s state.State, users access.Catalog, current DiagnosticsReadBook, change Change) (DiagnosticsReadBook, map[string][]byte, state.Code) {
	fail := func(writes map[string][]byte, code state.Code) (DiagnosticsReadBook, map[string][]byte, state.Code) {
		return current, writes, code
	}
	a, refused, code := adoptionOf(change, "diagnostics-read")
	if code != state.Applied {
		return fail(refused, code)
	}
	d := DiagnosticsReadAdoption{User: a.OldID}
	if len(a.Data) != 0 && (!strictAdoptData(a.Data, &d) || d.User != a.OldID) {
		return fail(refuseAdopt(AdoptDigestMismatch, "adopt diagnostics-read: the item's data is not the grant of "+a.OldID))
	}
	if len(a.Data) != 0 && len(d.Nodes) == 0 {
		// A grant of no server writes nothing, and the next import would send
		// the item again.
		return fail(refuseAdopt(AdoptCheckRefused, "adopt diagnostics-read: the grant of "+a.OldID+" names no server"))
	}
	var have []string
	if i := slices.IndexFunc(current.Grants, func(g DiagnosticsReadGrant) bool { return g.User == d.User }); i >= 0 {
		have = current.Grants[i].Nodes
	}
	var rec *adoptedSetting
	if i := slices.IndexFunc(current.Adopted, func(r settingProvenance) bool { return r.Target == d.User }); i >= 0 && have != nil {
		rec = current.Adopted[i].record(writtenDigest(have) != current.Adopted[i].Written)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the diagnostics grant of "+a.OldID)
	switch {
	case verdict == settingRefused:
		return fail(w, code)
	case verdict == settingNew && have != nil:
		return fail(refuseAdopt(AdoptExists, "adopt diagnostics-read: the account "+a.OldID+" already has a grant"))
	}
	var want []string
	if len(a.Data) != 0 {
		if _, ok := users.User(d.User); !ok {
			return fail(refuseAdopt(AdoptCheckRefused, "adopt diagnostics-read: the account "+d.User+" is not adopted yet"))
		}
		for _, name := range d.Nodes {
			if name != DiagnosticsAllNodes {
				id, ok := p.adoptedNodeID(s, name)
				if !ok {
					return fail(refuseAdopt(AdoptCheckRefused, "adopt diagnostics-read: the node "+name+" of "+a.OldID+" is not adopted yet"))
				}
				name = id
			}
			want = append(want, name)
		}
		slices.Sort(want)
	}
	next := DiagnosticsReadBook{Revision: current.Revision + 1, Grants: []DiagnosticsReadGrant{}}
	for _, g := range current.Grants {
		if g.User != d.User {
			next.Grants = append(next.Grants, g)
		}
	}
	for _, r := range current.Adopted {
		if r.Target != d.User {
			next.Adopted = append(next.Adopted, r)
		}
	}
	if want != nil {
		next.Grants = append(next.Grants, DiagnosticsReadGrant{User: d.User, Nodes: want})
		slices.SortFunc(next.Grants, func(x, y DiagnosticsReadGrant) int { return compareStrings(x.User, y.User) })
		next.Adopted = append(next.Adopted, provenanceOf(a, d.User, want))
	}
	if !next.Valid() {
		return fail(refuseAdopt(AdoptCheckRefused, "adopt diagnostics-read: the grant of "+a.OldID+" does not fit this cluster's grant rules"))
	}
	return next, nil, state.Applied
}

// AdoptedDiagnosticsReads lists the grants registered from an export, by old
// ID (the account).
func (p Policy) AdoptedDiagnosticsReads(s state.State) (map[string]AdoptedItem, error) {
	book, err := p.DiagnosticsReads(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, r := range book.Adopted {
		out[r.OldID] = AdoptedItem{Digest: r.ExportDigest, NewID: r.Target}
	}
	return out, nil
}

// ImageMergeAdoption is the Data of an "image-merge" item: a server, by name,
// with image merging on.
type ImageMergeAdoption struct{ Node string }

// adoptImageMerge turns merging on for the adopted server, or off when the
// item is gone from the new bundle.
func (p Policy) adoptImageMerge(s state.State, disk *imageMergeCheckpoint, change Change) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(change, "image-merge")
	if code != state.Applied {
		return refused, code
	}
	d := ImageMergeAdoption{Node: a.OldID}
	if len(a.Data) != 0 && (!strictAdoptData(a.Data, &d) || d.Node != a.OldID) {
		return refuseAdopt(AdoptDigestMismatch, "adopt image-merge: the item's data is not the server "+a.OldID)
	}
	id, ok := p.adoptedNodeID(s, d.Node)
	if !ok {
		return refuseAdopt(AdoptCheckRefused, "adopt image-merge: the node "+d.Node+" is not adopted yet")
	}
	i, on := slices.BinarySearch(disk.On, id)
	at := slices.IndexFunc(disk.Adopted, func(r settingProvenance) bool { return r.Target == id })
	var rec *adoptedSetting
	if at >= 0 && on {
		rec = disk.Adopted[at].record(false)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "image merging on "+a.OldID)
	switch {
	case verdict == settingRefused:
		return w, code
	case verdict == settingNew && on:
		return refuseAdopt(AdoptExists, "adopt image-merge: merging is already on for "+a.OldID)
	}
	disk.Adopted = slices.DeleteFunc(slices.Clone(disk.Adopted), func(r settingProvenance) bool { return r.Target == id })
	disk.On = slices.Clone(disk.On)
	switch {
	case len(a.Data) == 0:
		if on {
			disk.On = slices.Delete(disk.On, i, i+1)
		}
	default:
		if !on {
			if len(disk.On) >= maxImageMergeNodes {
				return refuseAdopt(AdoptCheckRefused, "adopt image-merge: the list of servers is full")
			}
			disk.On = slices.Insert(disk.On, i, id)
		}
		disk.Adopted = append(disk.Adopted, provenanceOf(a, id, true))
	}
	return nil, state.Applied
}

// AdoptedImageMerge lists the servers registered from an export, by name.
func (p Policy) AdoptedImageMerge(s state.State) (map[string]AdoptedItem, error) {
	disk, err := p.imageMerge(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, r := range disk.Adopted {
		out[r.OldID] = AdoptedItem{Digest: r.ExportDigest, NewID: r.Target}
	}
	return out, nil
}

// NodeShellAdoption is the Data of the "node-shell" item. Nodes and Grants
// name servers as the old cluster did.
type NodeShellAdoption struct {
	Enabled     bool
	MaxSessions int
	IdleSeconds int
	Nodes       []access.NodeShellNode  `json:",omitempty"`
	Grants      []access.NodeShellGrant `json:",omitempty"`
}

// nodeShellContent is a policy without its revision, for the "set here" and
// "changed since adopted" checks.
func nodeShellContent(p access.NodeShellPolicy) access.NodeShellPolicy {
	p = p.Clone()
	p.Revision = 0
	if len(p.Nodes) == 0 {
		p.Nodes = nil
	}
	if len(p.Grants) == 0 {
		p.Grants = nil
	}
	return p
}

// adoptNodeShell replaces the policy with the item's, or with the default when
// the item is gone. A policy somebody set here is not taken over.
func (p Policy) adoptNodeShell(s state.State, users access.Catalog, b *NodeShellBook, change Change) (map[string][]byte, state.Code) {
	a, refused, code := adoptionOf(change, "node-shell")
	if code != state.Applied {
		return refused, code
	}
	if a.OldID != "policy" {
		return refuseAdopt(AdoptDigestMismatch, "adopt node-shell: the item is not the policy")
	}
	var rec *adoptedSetting
	if b.Adopted != nil {
		rec = b.Adopted.record(writtenDigest(nodeShellContent(b.Policy)) != b.Adopted.Written)
	}
	verdict, w, code := adoptSettingCheck(a, rec, "the node shell policy")
	switch {
	case verdict == settingRefused:
		return w, code
	case verdict == settingNew && writtenDigest(nodeShellContent(b.Policy)) != writtenDigest(nodeShellContent(access.DefaultNodeShellPolicy())):
		return refuseAdopt(AdoptExists, "adopt node-shell: the node shell policy is already set in this cluster")
	}
	next := access.DefaultNodeShellPolicy()
	if len(a.Data) != 0 {
		var d NodeShellAdoption
		if !strictAdoptData(a.Data, &d) {
			return refuseAdopt(AdoptDigestMismatch, "adopt node-shell: the item's data is not the node shell policy")
		}
		node := func(name string) (string, bool) { return p.adoptedNodeID(s, name) }
		var err error
		if next, err = next.SetGlobal(next.Revision, d.Enabled, d.MaxSessions, d.IdleSeconds); err != nil {
			return refuseAdopt(AdoptCheckRefused, "adopt node-shell: the limits are not ones this cluster accepts")
		}
		for _, n := range d.Nodes {
			id, ok := node(n.Node)
			if !ok {
				return refuseAdopt(AdoptCheckRefused, "adopt node-shell: the node "+n.Node+" is not adopted yet")
			}
			n.Node = id
			if next, err = next.SetNode(next.Revision, n); err != nil {
				return refuseAdopt(AdoptCheckRefused, "adopt node-shell: a server setting is not one this cluster accepts")
			}
		}
		for _, g := range d.Grants {
			if _, ok := users.User(g.User); !ok {
				return refuseAdopt(AdoptCheckRefused, "adopt node-shell: the account "+g.User+" is not adopted yet")
			}
			ids := make([]string, len(g.Nodes))
			for i, name := range g.Nodes {
				id, ok := node(name)
				if !ok {
					return refuseAdopt(AdoptCheckRefused, "adopt node-shell: the node "+name+" granted to "+g.User+" is not adopted yet")
				}
				ids[i] = id
			}
			g.Nodes = ids
			if next, err = next.SetGrant(next.Revision, g); err != nil {
				return refuseAdopt(AdoptCheckRefused, "adopt node-shell: the grant of "+g.User+" is not one this cluster accepts")
			}
		}
	}
	if b.Policy.Revision == ^uint64(0) {
		return nil, state.Invalid
	}
	next.Revision = b.Policy.Revision + 1
	b.Policy = next
	// The policy is not the replay of set commands: it becomes the base the
	// later changes apply to.
	base := next.Clone()
	b.Base, b.Changes, b.Adopted = &base, nil, nil
	if len(a.Data) != 0 {
		provenance := provenanceOf(a, "", nodeShellContent(next))
		b.Adopted = &provenance
	}
	return nil, state.Applied
}

// AdoptedNodeShell lists the policy when it came from an export.
func (p Policy) AdoptedNodeShell(s state.State) (map[string]AdoptedItem, error) {
	b, err := p.NodeShells(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	if b.Adopted != nil {
		out[b.Adopted.OldID] = AdoptedItem{Digest: b.Adopted.ExportDigest, NewID: b.Adopted.OldID}
	}
	return out, nil
}
