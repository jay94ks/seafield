// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// AdoptStorageAction registers a node storage root from an export of an older
// cluster (next-version/adopt-command.md). Its payload is exportbundle.Adoption.
const AdoptStorageAction = "adopt-storage"

// StorageAdoption is the Data of a "storage" item: the root's definition and
// whether it is the node's archive default. The key, generation, revision and
// attestation are the new cluster's own.
type StorageAdoption struct {
	Node, ID, Path string
	Tenants        []string
	AllTenants     bool   `json:",omitempty"`
	CapacityBytes  uint64 `json:",omitempty"`
	ArchiveDefault bool   `json:",omitempty"`
}

// adoptStorage is the adopt-storage reduction on the roots of the node storage
// book. It never creates a root over one that exists (ADOPT_EXISTS); the same
// export digest again is ADOPT_ALREADY. The node has to be joined (named
// refusal), and the tenants of the policy have to be adopted first. The node
// attests the path itself afterwards, as for any added root.
func (p Policy) adoptStorage(s state.State, c access.Catalog, roots nodestorage.Catalog, op UserOperation) (nodestorage.Catalog, map[string][]byte, state.Code) {
	refuse := func(code, reason string) (nodestorage.Catalog, map[string][]byte, state.Code) {
		w, rc := state.RefuseCode(code, reason)
		return roots, w, rc
	}
	a, refused, code := adoptionOf(op.Change, "storage")
	if code != state.Applied {
		return roots, refused, code
	}
	var d StorageAdoption
	if !strictAdoptData(a.Data, &d) || a.OldID != d.Node+"/"+d.ID {
		return refuse(AdoptDigestMismatch, "adopt storage: the item's data is not the storage "+a.OldID)
	}
	// The export names the node by its name; the root is kept under the id of
	// the node adopted for that name.
	node, named := p.adoptedNodeID(s, d.Node)
	if !named {
		return refuse(AdoptCheckRefused, "adopt storage: the node "+d.Node+" of "+a.OldID+" was not re-registered")
	}
	switch roots.AdoptStatus(node, d.ID, a.Digest) {
	case "same":
		return refuse(AdoptAlready, "adopt storage: "+a.OldID+" is already adopted from this export")
	case "other":
		return refuse(AdoptExists, "adopt storage: a storage "+d.ID+" already exists on node "+d.Node)
	}
	key, err := p.workNodeOwner(s, node)
	if err != nil {
		return refuse(AdoptCheckRefused, "adopt storage: the node "+d.Node+" is not in the cluster")
	}
	for _, t := range slices.Sorted(slices.Values(d.Tenants)) {
		if _, ok := c.Tenant(t); !ok {
			return refuse(AdoptCheckRefused, "adopt storage: the tenant "+t+" of "+a.OldID+" is not adopted yet")
		}
	}
	definition := nodestorage.Definition{Node: node, Key: key, ID: d.ID, Path: d.Path, Tenants: d.Tenants, AllTenants: d.AllTenants, CapacityBytes: d.CapacityBytes}
	next, err := roots.Adopt(c, op.Session.User, definition, d.ArchiveDefault, nodestorage.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision})
	switch {
	case errors.Is(err, access.ErrDenied):
		return roots, nil, state.Forbidden
	case err != nil:
		return refuse(AdoptCheckRefused, "adopt storage: "+a.OldID+" does not fit this cluster's storage rules (path, overlap, count)")
	}
	return next, nil, state.Applied
}

// AdoptedStorage lists the roots registered from an export, by old ID.
func (p Policy) AdoptedStorage(s state.State) (map[string]AdoptedItem, error) {
	out := map[string]AdoptedItem{}
	roots, err := p.NodeStorage(s)
	if err != nil {
		return nil, err
	}
	for _, r := range roots.AdoptedRoots() {
		out[r.Adopted.OldID] = AdoptedItem{Digest: r.Adopted.ExportDigest, NewID: r.Definition.Node + "/" + r.Definition.ID}
	}
	return out, nil
}
