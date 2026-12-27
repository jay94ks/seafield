// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/tenancy"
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
	// OldOwners are the org.sfc.owner label values the old cluster's engine
	// resources of this node carry ("<cluster hex>/<key hex>", one per identity
	// key the node has had), sorted and without a duplicate. The adoption keeps
	// them with its signed original; the cutover reads them to recognize the
	// node's old containers.
	OldOwners []string `json:",omitempty"`
	// OldNodeID is the id the old cluster knows this node by now. The names of
	// the old cluster's networks on the node are keyed by it, so the cutover
	// needs it whenever there are OldOwners.
	OldNodeID string `json:",omitempty"`
}

// maxOldOwners is the most owner labels one node can have: its first key and up
// to 32 rotations.
const maxOldOwners = 33

func validOldOwners(owners []string) bool {
	if len(owners) > maxOldOwners || !sort.StringsAreSorted(owners) {
		return false
	}
	for i, o := range owners {
		cluster, key, ok := strings.Cut(o, "/")
		if !ok || !validHex32(cluster) || !validHex32(key) || i > 0 && owners[i-1] == o {
			return false
		}
	}
	return true
}

func validHex32(s string) bool {
	raw, err := hex.DecodeString(s)
	return err == nil && len(raw) == 32 && s == strings.ToLower(s)
}

func (d NodeAdoptionData) valid() bool {
	reason := d.CordonReason
	return validOldOwners(d.OldOwners) && (d.OldNodeID == "" || nodeid.Text(d.OldNodeID)) && config.ValidNodeName(d.Name) && (d.Cordoned || reason == "") && utf8.ValidString(reason) && utf8.RuneCountInString(reason) <= 256 && !strings.ContainsAny(reason, "\x00\r\n")
}

// CheckNodeItem refuses a "nodes" item whose old node the cutover could not
// find, naming the node, so that an import stops before it adopts anything.
// What else the data must be is for adopt-node to decide.
func CheckNodeItem(data []byte) error {
	var d NodeAdoptionData
	if json.Unmarshal(data, &d) != nil {
		return nil
	}
	if d.lacksOldNodeID() {
		return fmt.Errorf("adopt nodes: the node %s has old owners and no old node id; export again with a build that writes it", d.Name)
	}
	if d.OldNodeID != "" && !nodeid.Text(d.OldNodeID) {
		return fmt.Errorf("adopt nodes: the node %s has an old node id that is not a node id: %q", d.Name, d.OldNodeID)
	}
	return nil
}

func (d NodeAdoptionData) lacksOldNodeID() bool { return len(d.OldOwners) > 0 && d.OldNodeID == "" }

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
	if data.lacksOldNodeID() {
		return state.RefuseCode(AdoptCheckRefused, "adopt nodes: the node "+data.Name+" has old owners and no old node id; export again with a build that writes it")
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

// OldNode is what the adoption of a node keeps of it in the old cluster.
type OldNode struct {
	ID     string
	Owners []string
}

// AdoptedOldNodes lists, by node ID, the old node of the nodes bound to an
// export, read from the signed original the adoption keeps.
func (p Policy) AdoptedOldNodes(s state.State) (map[string]OldNode, error) {
	d, err := p.Members(s)
	if err != nil {
		return nil, err
	}
	out := map[string]OldNode{}
	for _, row := range d.ActiveAdoptions() {
		var origin UserOperation
		if canonical(row.Origin, &origin) != nil {
			return nil, ErrCatalog
		}
		_, data, ok := nodeAdoptOf(origin.Change)
		if !ok {
			return nil, ErrCatalog
		}
		out[row.Node] = OldNode{ID: data.OldNodeID, Owners: slices.Clone(data.OldOwners)}
	}
	return out, nil
}

// OldBridge says which network of the old cluster the Bridge key of an app or
// of a tenant network registered from an export takes over: the same key with
// the old node's id, made by one of the node's old owners. ok is false for any
// other Bridge.
func (p Policy) OldBridge(s state.State, key string) (oldKey string, owners []string, ok bool, err error) {
	parts := strings.Split(key, "/")
	var adopted bool
	if source, e := tenancy.ParseSourceIdentity(key); e == nil {
		// control/network-sources/bridge/TENANT/NETWORK/NODE
		if source.Kind != "bridge" || source.Tenant == "" {
			return "", nil, false, nil
		}
		r, err := p.Resources(s)
		if err != nil {
			return "", nil, false, err
		}
		adopted = slices.ContainsFunc(r.Networks.AdoptedNetworks(), func(v tenancy.AdoptedNetwork) bool {
			return v.Tenant == source.Tenant && v.Name == source.Network
		})
	} else if len(parts) == 6 && parts[0] == "network" && parts[1] == "bridge" {
		// network/bridge/TENANT/APP/ALIAS/NODE
		apps, err := p.readOnlyApps(s)
		if err != nil {
			return "", nil, false, err
		}
		adopted = apps.entry(appKey(parts[2], parts[3])).Adopted != nil
	}
	if !adopted {
		return "", nil, false, nil
	}
	nodes, err := p.AdoptedOldNodes(s)
	if err != nil {
		return "", nil, false, err
	}
	old := nodes[parts[5]]
	if old.ID == "" || len(old.Owners) == 0 {
		return "", nil, false, nil
	}
	parts[5] = old.ID
	return strings.Join(parts, "/"), old.Owners, true, nil
}

// NewNodeIDs turns node ids of the old cluster, as an export carries them,
// into the ids of the nodes of this cluster bound to those old nodes by an
// adoption. An id in a bundle is always an old one: the table of adopted nodes
// decides, never that an id of that form happens to exist here. The ids come
// back in the order given. missing is the first old id no adopted node
// answers to ("" when every id was found); nothing is mapped then.
func (p Policy) NewNodeIDs(s state.State, old []string) (ids []string, missing string, err error) {
	if len(old) == 0 {
		return nil, "", nil
	}
	nodes, err := p.AdoptedOldNodes(s)
	if err != nil {
		return nil, "", err
	}
	byOld := make(map[string]string, len(nodes))
	for id, n := range nodes {
		if n.ID != "" {
			byOld[n.ID] = id
		}
	}
	ids = make([]string, 0, len(old))
	for _, o := range old {
		id, ok := byOld[o]
		if !ok {
			return nil, o, nil
		}
		ids = append(ids, id)
	}
	return ids, "", nil
}
