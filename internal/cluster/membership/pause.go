// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/identity"
)

// Pause is a node cleared before a reboot (sfcli node pause). It is its own
// mark: lifting it leaves a cordon as it is. The stop order, its progress and
// the marks of stopped containers are the node's own live data.
type Pause struct {
	Node    string
	Enabled bool
	// Revision counts the changes of this node's mark.
	Revision uint64
	// At is when the pause was set (unix seconds), by the signed request.
	At int64 `json:",omitempty"`
	// Hold keeps the pause until a new boot or resume.
	Hold   bool `json:",omitempty"`
	Origin json.RawMessage
}

// PauseView is a pause mark without its signed original.
type PauseView struct {
	Enabled  bool
	Hold     bool `json:",omitempty"`
	Revision uint64
	At       int64
}

// Pause returns node id's mark; the zero value when it was never set.
func (d Directory) Pause(id string) Pause {
	for _, row := range d.Pauses {
		if row.Node == id {
			row.Origin = bytes.Clone(row.Origin)
			return row
		}
	}
	return Pause{}
}

// SetPause sets or lifts node id's mark. expected is the mark's revision.
func (d Directory) SetPause(id string, expected uint64, enabled, hold bool, at int64, origin []byte) (Directory, error) {
	if !d.writable() || len(origin) == 0 || len(origin) > 64<<10 || !json.Valid(origin) || at < 0 || enabled && at == 0 || !enabled && hold {
		return d, ErrMember
	}
	entry, ok := d.Entry(id)
	key, err := identity.ParseKey(entry.CurrentPeer().Key)
	if !ok || err != nil || !d.MemberKey(key) {
		return d, ErrMember
	}
	current := d.Pause(id)
	if expected != current.Revision || current.Enabled == enabled {
		return d, ErrMember
	}
	if !enabled {
		at = current.At
	}
	d = clone(d)
	d.Revision++
	next := Pause{Node: id, Enabled: enabled, Revision: current.Revision + 1, At: at, Hold: hold, Origin: bytes.Clone(origin)}
	i, found := slices.BinarySearchFunc(d.Pauses, id, func(p Pause, id string) int {
		if p.Node < id {
			return -1
		}
		if p.Node > id {
			return 1
		}
		return 0
	})
	if found {
		d.Pauses[i] = next
	} else {
		d.Pauses = slices.Insert(d.Pauses, i, next)
	}
	return d, d.Validate()
}

func (d Directory) validatePauses() error {
	if len(d.Pauses) > len(d.Entries) {
		return ErrMember
	}
	previous := ""
	for _, row := range d.Pauses {
		_, ok := d.Entry(row.Node)
		if !ok || row.Node <= previous || row.Revision == 0 || row.Revision > d.Revision || row.At <= 0 || len(row.Origin) == 0 || len(row.Origin) > 64<<10 || !json.Valid(row.Origin) {
			return ErrMember
		}
		previous = row.Node
	}
	return nil
}

func ownPauses(rows []Pause) []Pause {
	if rows == nil {
		return nil
	}
	n := slices.Clone(rows)
	for i := range n {
		n[i].Origin = bytes.Clone(n[i].Origin)
	}
	return n
}
