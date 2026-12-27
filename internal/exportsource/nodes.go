// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// NodeFact is what the export reads of one server of the old cluster. Problem
// is set by the reader when the server is not in a state the export can carry
// (draining, being removed, not yet a full member); the export then refuses.
type NodeFact struct {
	Name string
	// ID is the old cluster's current id of the node (16 hex digits). The new
	// cluster compares a whole network key with it, never a part.
	ID       string
	Revision uint64
	Cordoned bool
	Reason   string
	Problem  string
	// Owners are the owner labels the old cluster's engine resources of this
	// node can carry: one value per identity key the node has had.
	Owners []string
}

// NodeData is the Data of a "nodes" item. The old node key, endpoint and join
// id never appear: the operator joins a node of the same name to the new
// cluster first, and adopt maps the name onto it.
type NodeData struct {
	Name         string
	Cordoned     bool   `json:",omitempty"`
	CordonReason string `json:",omitempty"`
	// OldNodeID is the node's current id in the old cluster, 16 hex digits.
	OldNodeID string `json:",omitempty"`
	// OldOwners are the values of the engine label org.sfc.owner that this
	// node's containers, volumes and networks carry in the old cluster, as
	// engine.Owner writes them ("<cluster hex>/<key hex>", 64 hex digits each
	// side): one for every identity key the node has had, sorted, no duplicate.
	// The new cluster uses them to tell an old container of this node from
	// anything else.
	OldOwners []string `json:",omitempty"`
}

// Nodes converts the servers into records. OldID is the node name.
func Nodes(all []NodeFact) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, n := range all {
		if n.Problem != "" {
			return nil, fmt.Errorf("exportsource: node %s: %s", n.Name, n.Problem)
		}
		d := NodeData{Name: n.Name, OldNodeID: n.ID, Cordoned: n.Cordoned, OldOwners: slices.Clone(n.Owners)}
		slices.Sort(d.OldOwners)
		d.OldOwners = slices.Compact(d.OldOwners)
		if n.Cordoned {
			d.CordonReason = n.Reason
		}
		raw, err := json.Marshal(d)
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: n.Name, OldRevision: max(n.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}

// StorageData is the Data of a "storage" item: the root's definition without
// its key, generation, revision, attestation or closed state; the new cluster
// makes those.
type StorageData struct {
	Node           string
	ID, Path       string
	Tenants        []string
	AllTenants     bool   `json:",omitempty"`
	CapacityBytes  uint64 `json:",omitempty"`
	ArchiveDefault bool   `json:",omitempty"`
}

// Storage converts the node storage roots. names maps a node's ID in the old
// catalog to its name. OldID is "node/rootID". A draining or closed root
// refuses the export.
func Storage(roots []nodestorage.Root, names map[string]string) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, r := range roots {
		d := r.Definition
		name, ok := names[d.Node]
		if !ok {
			return nil, fmt.Errorf("exportsource: storage root %s of an unknown node", d.ID)
		}
		if r.Draining || r.Closed != nil {
			return nil, fmt.Errorf("exportsource: storage root %s/%s is draining or closed: finish that before the export", name, d.ID)
		}
		tenants := slices.Clone(d.Tenants)
		sort.Strings(tenants)
		raw, err := json.Marshal(StorageData{Node: name, ID: d.ID, Path: d.Path, Tenants: tenants, AllTenants: d.AllTenants, CapacityBytes: d.CapacityBytes, ArchiveDefault: r.ArchiveDefault})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: name + "/" + d.ID, OldRevision: max(r.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
