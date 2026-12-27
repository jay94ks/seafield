// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	registry "github.com/jay94ks/seafield/internal/registry"
)

// AdoptRegistryAction registers a hosted registry from an export of an older
// cluster (next-version/adopt-command.md). Its payload is exportbundle.Adoption.
// The registry's data is its volume, adopted in place before (adopt-volume): the
// registry is registered stopped over it, and the import starts it with the
// ordinary start-registry once the volume is registered. The signed adopt
// operation is the registry's original (Initial and Definition); a start or an
// edit later replaces it exactly as for a registry made by put-registry.
const AdoptRegistryAction = "adopt-registry"

// RegistryAdoptionData is the Data of a hosted "registries" item: the old
// specification as it was. The cluster and the volume generation in it are the
// old cluster's; adopt writes the new ones, and registers the registry stopped.
type RegistryAdoptionData struct {
	Type string
	Spec registry.Specification
}

// RegistryAdopted says an entry was registered from an export.
type RegistryAdopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	// Node is the id, in this cluster, of the node the bundle names by its old
	// id (the specification of the signed original keeps the old one). The
	// adoption stores it once, from the nodes adopted; every later check of the
	// stored entry against its original reads it from here.
	Node string `json:",omitempty"`
}

// registryAdoptOf decodes an adopt-registry change into the item and the
// specification it registers: the old one with this cluster, the volume
// generation of an adopted volume and the registry stopped.
func registryAdoptOf(cluster [32]byte, change Change) (exportbundle.Adoption, registry.Specification, bool) {
	var a exportbundle.Adoption
	var d RegistryAdoptionData
	if canonical(change.Payload, &a) != nil || change.Expected != 0 || !strictAdoptData(a.Data, &d) || d.Type != "hosted" {
		return a, registry.Specification{}, false
	}
	spec := d.Spec
	spec.Volume.Cluster, spec.Volume.Generation, spec.Enabled = cluster, 1, false
	if a.OldID != "hosted/"+spec.Tenant+"/"+spec.ID || spec.Validate(cluster) != nil {
		return a, registry.Specification{}, false
	}
	return a, spec, true
}

// registrySpecOf is the specification a definition change stands for: a put's
// own, or an adoption's.
func (p Policy) registrySpecOf(change Change) (registry.Specification, bool) {
	switch change.Action {
	case "put-registry":
		var put RegistryPut
		return put.Spec, canonical(change.Payload, &put) == nil
	case AdoptRegistryAction:
		_, spec, ok := registryAdoptOf(p.Cluster, change)
		return spec, ok
	}
	return registry.Specification{}, false
}

// reduceRegistryAdopt is the adopt-registry reduction.
func (p Policy) reduceRegistryAdopt(s state.State, users access.Catalog, book Registries, op UserOperation) (map[string][]byte, state.Code) {
	a, spec, ok := registryAdoptOf(p.Cluster, op.Change)
	if !ok {
		return nil, state.Invalid
	}
	if refused, code := checkedAdoption(a, "registries"); code != state.Applied {
		return refused, code
	}
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	key := spec.Tenant + "/" + spec.ID
	if entry, exists := book.entries[key]; exists {
		if entry.Adopted != nil && entry.Adopted.ExportDigest == a.Digest {
			return refuse(AdoptAlready, "adopt registries: "+a.OldID+" is already adopted from this export")
		}
		return refuse(AdoptExists, "adopt registries: a registry "+key+" already exists")
	}
	if held, err := p.RegistryMaintenancePending(s, spec.Tenant, spec.ID); err != nil || held {
		return refuse(AdoptCheckRefused, "adopt registries: maintenance is pending on "+key)
	}
	if len(book.entries) >= maxRegistries {
		return refuse(AdoptCheckRefused, "adopt registries: the registries are full")
	}
	if _, exists := users.Tenant(spec.Tenant); !exists && spec.Tenant != "" {
		return refuse(AdoptCheckRefused, "adopt registries: the tenant "+spec.Tenant+" of "+a.OldID+" is not adopted yet")
	}
	// The bundle names the node by the old cluster's id: the entry is kept
	// under the id of the node adopted for it.
	ids, missing, err := p.NewNodeIDs(s, []string{spec.Node})
	if err != nil {
		return nil, state.Invalid
	}
	if missing != "" {
		return refuse(AdoptCheckRefused, "adopt registries: the registry "+a.OldID+" names the old node "+missing+", which was not re-registered")
	}
	node := ids[0]
	spec.Node = node
	if err := p.authorizeRegistryOn(users, op.Session, op.At, spec.Tenant, node); err != nil {
		return nil, state.Forbidden
	}
	owner, err := p.nodeOwner(s, node)
	if err != nil {
		return refuse(AdoptCheckRefused, "adopt registries: the node "+spec.Node+" of "+a.OldID+" is not in the cluster")
	}
	v, err := p.Volumes(s)
	if err != nil {
		return nil, state.Invalid
	}
	row, volumeErr := p.registryVolume(v, spec)
	volumeOwner, _ := row.State.Owner()
	switch {
	case volumeErr != nil && v.volumeCreating(spec.Volume):
		return refuse(AdoptCheckRefused, "adopt registries: the data volume of "+a.OldID+" is still being adopted")
	case volumeErr != nil:
		return refuse(AdoptCheckRefused, "adopt registries: the data volume of "+a.OldID+" is not adopted yet")
	case volumeOwner.Node != node:
		return refuse(AdoptCheckRefused, "adopt registries: the data volume of "+a.OldID+" is on another node than the registry")
	case row.Adopted == nil:
		return refuse(AdoptCheckRefused, "adopt registries: the data volume of "+a.OldID+" was not adopted from the export")
	}
	book.entries[key] = RegistryEntry{Spec: spec, Revision: 1, DataOwner: owner, Initial: op, Definition: op, Origin: op,
		Adopted: &RegistryAdopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Node: node}}
	writes, code := p.registryCheckpoint(s, book)
	if code != state.Applied {
		return refuse(AdoptCheckRefused, "adopt registries: "+a.OldID+" does not fit this cluster's registries (address, authority or port in use)")
	}
	return writes, code
}

// AdoptedRegistries lists the registries registered from an export, by old ID.
func (p Policy) AdoptedRegistries(s state.State) (map[string]AdoptedItem, error) {
	book, err := p.Registries(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, e := range book.Entries() {
		if e.Adopted != nil && !e.Deleted {
			out[e.Adopted.OldID] = AdoptedItem{Digest: e.Adopted.ExportDigest, NewID: e.Spec.Tenant + "/" + e.Spec.ID}
		}
	}
	return out, nil
}
