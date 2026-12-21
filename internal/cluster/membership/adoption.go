// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/identity"
)

// NodeAdoption records that a joined node was bound to a node of an older
// cluster by an export (control adopt-node). The node itself is made by the
// ordinary join; the record keeps only the provenance: which export item, its
// digest and the signed adopt operation that carries it.
type NodeAdoption struct {
	Node         string
	ExportDigest string
	OldID        string
	OldRevision  uint64
	Origin       json.RawMessage
}

// Adoption is the adoption record of a node.
func (d Directory) Adoption(id string) (NodeAdoption, bool) {
	for _, row := range d.Adoptions {
		if row.Node == id {
			return row, true
		}
	}
	return NodeAdoption{}, false
}

// ActiveAdoptions are the adoption records of nodes that are still in the
// cluster. A removed or retired node keeps its member record and so its
// adoption row, but the old node it was bound to may be adopted again by the
// node that took its place; readers of "what was adopted" skip the gone ones.
func (d Directory) ActiveAdoptions() []NodeAdoption {
	out := make([]NodeAdoption, 0, len(d.Adoptions))
	for _, row := range d.Adoptions {
		if _, gone := d.GonePhase(row.Node); !gone {
			out = append(out, row)
		}
	}
	return out
}

// SetAdoption records an adoption of a joined node, and with cordon true also
// cordons it, both under the one signed origin. A node that was cordoned
// before (or adopted before) is refused.
func (d Directory) SetAdoption(id string, adoption NodeAdoption, cordon bool) (Directory, error) {
	if !d.writable() || len(adoption.Origin) == 0 || len(adoption.Origin) > 64<<10 || !json.Valid(adoption.Origin) {
		return d, ErrMember
	}
	entry, ok := d.Entry(id)
	key, err := identity.ParseKey(entry.CurrentPeer().Key)
	if !ok || err != nil || !d.MemberKey(key) {
		return d, ErrMember
	}
	if _, exists := d.Adoption(id); exists || d.Cordon(id).Revision != 0 {
		return d, ErrMember
	}
	if cordon {
		if d, err = d.SetCordon(id, 0, true, adoption.Origin); err != nil {
			return d, err
		}
	}
	d = clone(d)
	if !cordon {
		d.Revision++
	}
	adoption.Node, adoption.Origin = id, bytes.Clone(adoption.Origin)
	d.Adoptions = append(d.Adoptions, adoption)
	slices.SortFunc(d.Adoptions, func(a, b NodeAdoption) int { return strings.Compare(a.Node, b.Node) })
	return d, d.Validate()
}

func (d Directory) validateAdoptions() error {
	if len(d.Adoptions) > len(d.Entries) {
		return ErrMember
	}
	previous := ""
	for _, row := range d.Adoptions {
		_, ok := d.Entry(row.Node)
		if !ok || row.Node <= previous || row.ExportDigest == "" || row.OldID == "" || len(row.Origin) == 0 || len(row.Origin) > 64<<10 || !json.Valid(row.Origin) {
			return ErrMember
		}
		previous = row.Node
	}
	return nil
}
