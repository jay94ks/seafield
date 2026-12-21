// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// AdoptNodeAction binds a node of an older cluster to a node that joined this
// cluster under the same name (next-version/adopt-command.md, kind "nodes").
// Its payload is exportbundle.Adoption. The node is not made here: the operator
// joins it first, with a new node key. The old key, endpoint and join ID are
// not carried. The action keeps the provenance on the directory and applies
// the old cordon, both under the one signed adopt operation.
const AdoptNodeAction = "adopt-node"

// NodeAdoptionData is the Data of a "nodes" item.
type NodeAdoptionData struct {
	Name         string
	Cordoned     bool   `json:",omitempty"`
	CordonReason string `json:",omitempty"`
}

func (d NodeAdoptionData) valid() bool {
	reason := d.CordonReason
	return config.ValidNodeName(d.Name) && (d.Cordoned || reason == "") && utf8.ValidString(reason) && utf8.RuneCountInString(reason) <= 256 && !strings.ContainsAny(reason, "\x00\r\n")
}

// nodeAdoptOf decodes an adopt-node change into the item and its data.
func nodeAdoptOf(change Change) (exportbundle.Adoption, NodeAdoptionData, bool) {
	var a exportbundle.Adoption
	var d NodeAdoptionData
	if canonical(change.Payload, &a) != nil || change.Expected != 0 || !strictAdoptData(a.Data, &d) || !d.valid() || a.OldID != d.Name {
		return a, d, false
	}
	return a, d, true
}

// reduceNodeAdopt is the adopt-node reduction.
func (p Policy) reduceNodeAdopt(s state.State, d membership.Directory, op UserOperation) (map[string][]byte, state.Code) {
	a, data, ok := nodeAdoptOf(op.Change)
	if !ok {
		return nil, state.Invalid
	}
	if refused, code := checkedAdoption(a, "nodes"); code != state.Applied {
		return refused, code
	}
	id, found := d.Live(nodeid.Name(data.Name))
	if !found {
		return state.RefuseCode(AdoptCheckRefused, "adopt nodes: no node named "+data.Name+" has joined this cluster yet")
	}
	if entry, joined := d.Entry(id); !joined || !membership.FullMember(entry) {
		return state.RefuseCode(AdoptCheckRefused, "adopt nodes: the node "+data.Name+" has not finished joining")
	}
	if have, exists := d.Adoption(id); exists {
		if have.ExportDigest == a.Digest {
			return state.RefuseCode(AdoptAlready, "adopt nodes: "+data.Name+" is already adopted from this export")
		}
		return state.RefuseCode(AdoptExists, "adopt nodes: the node "+data.Name+" is already bound to another export")
	}
	if d.Cordon(id).Revision != 0 {
		return state.RefuseCode(AdoptCheckRefused, "adopt nodes: the node "+data.Name+" was cordoned here before the adoption")
	}
	origin, err := json.Marshal(op)
	if err != nil {
		return nil, state.Invalid
	}
	next, err := d.SetAdoption(id, membership.NodeAdoption{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Origin: origin}, data.Cordoned)
	if err != nil {
		return state.RefuseCode(AdoptCheckRefused, "adopt nodes: the node "+data.Name+" cannot take the adoption now")
	}
	return p.memberCheckpoint(s, next)
}

// AdoptedNodes lists the nodes bound to an export, by old ID (the name).
func (p Policy) AdoptedNodes(s state.State) (map[string]AdoptedItem, error) {
	d, err := p.Members(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, row := range d.ActiveAdoptions() {
		out[row.OldID] = AdoptedItem{Digest: row.ExportDigest, NewID: row.Node}
	}
	return out, nil
}

// validateNodeAdoptions checks the adoption rows and the cordon rows whose
// original is an adopt-node.
func (p Policy) validateNodeAdoptions(d membership.Directory) error {
	for _, row := range d.Adoptions {
		var origin UserOperation
		if canonical(row.Origin, &origin) != nil || origin.VerifyOriginal(p.Cluster) != nil || origin.Change.Action != AdoptNodeAction {
			return ErrCatalog
		}
		a, data, ok := nodeAdoptOf(origin.Change)
		if !ok || a.Digest != row.ExportDigest || a.OldID != row.OldID || a.OldRevision != row.OldRevision || string(d.Name(row.Node)) != data.Name {
			return ErrCatalog
		}
	}
	return nil
}
