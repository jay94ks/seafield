// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// VolumeFact is what the export reads of one registered volume, with the
// owner already named by its server's name.
type VolumeFact struct {
	Scope         volumes.Scope
	Revision      uint64
	Node          string // owner server's name; "" if the owner is not a known server
	Native        string
	Fixed         bool
	FixedRoot     string // node storage root ID of a fixed directory
	FixedPath     string // path below that root
	Retain        bool
	CapacityBytes uint64
	Busy          bool // a move, backup or restore is pending
	// Owner is the engine owner label the old cluster put on the native
	// directory (derived from the old cluster ID and the node key); UID, GID
	// and Mode are the directory's, from the old native spec. Only a managed
	// volume has them.
	Owner          string
	UID, GID, Mode uint32
	Deleted        bool
	// Remote is the volume's network access setting (single-writer or shared),
	// "" when it is not shared.
	Remote string
}

// VolumeData is the Data of a "volumes" item: which native directory of which
// node holds the volume. The data itself stays where it is: the new owner
// node reads its own disk marker at adopt time and refuses a mismatch.
type VolumeData struct {
	Tenant, App, ID string
	Registry        string `json:",omitempty"`
	Images          string `json:",omitempty"`
	Node            string
	Native          string
	Fixed           bool   `json:",omitempty"`
	FixedRoot       string `json:",omitempty"`
	FixedPath       string `json:",omitempty"`
	Retain          bool   `json:",omitempty"`
	CapacityBytes   uint64 `json:",omitempty"`
	// Owner is the old owner label of the native directory (which the new
	// cluster cannot relabel), UID/GID/Mode its permissions. Managed volumes only.
	Owner string `json:",omitempty"`
	UID   uint32 `json:",omitempty"`
	GID   uint32 `json:",omitempty"`
	Mode  uint32 `json:",omitempty"`
	// Remote is the network access setting the new cluster sets once the volume
	// is adopted: single-writer or shared. Absent when the volume is not shared.
	Remote string `json:",omitempty"`
}

// Volumes converts the registered volumes. OldID is the scope key. A deleted
// volume is dropped; a volume with a pending move, backup or restore, or whose
// owner is not a known server, refuses the export.
func Volumes(all []VolumeFact) ([]exportbundle.Record, error) {
	var out []exportbundle.Record
	for _, v := range all {
		if v.Deleted {
			continue
		}
		key := v.Scope.Key()
		if v.Busy {
			return nil, fmt.Errorf("exportsource: volume %s has a move, backup or restore in progress: let it finish before the export", key)
		}
		if !v.Fixed && v.Owner == "" {
			return nil, fmt.Errorf("exportsource: volume %s has no owner label on its native directory", key)
		}
		if v.Node == "" || v.Native == "" {
			return nil, fmt.Errorf("exportsource: volume %s has no owner server or native directory", key)
		}
		raw, err := json.Marshal(VolumeData{Tenant: v.Scope.Tenant, App: v.Scope.App, ID: v.Scope.ID, Registry: v.Scope.Registry, Images: v.Scope.Images,
			Node: v.Node, Native: v.Native, Fixed: v.Fixed, FixedRoot: v.FixedRoot, FixedPath: v.FixedPath, Retain: v.Retain, CapacityBytes: v.CapacityBytes,
			Owner: v.Owner, UID: v.UID, GID: v.GID, Mode: v.Mode, Remote: v.Remote})
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.Record{OldID: key, OldRevision: max(v.Revision, 1), Data: raw})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OldID < out[j].OldID })
	return out, nil
}
