// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/images"
)

// AdoptExternalRegistryAction registers an external registry source from an
// export of an older cluster (next-version/adopt-command.md, kind "registries"
// with Type "external"). Its payload is exportbundle.Adoption. The source is
// only a definition: no reader is bound, so nothing runs until an app pulls
// through it. The credential and CA it names are secrets adopted by their own
// items; this action does not read them. The signed adopt operation is the
// entry's Definition and Origin, exactly as a put-external-registry would be.
const AdoptExternalRegistryAction = "adopt-external-registry"

// ExternalRegistryAdoptionData is the Data of an external "registries" item.
type ExternalRegistryAdoptionData struct {
	Type string
	Spec images.Source
}

// ExternalRegistryAdopted says an entry was registered from an export.
type ExternalRegistryAdopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
}

// externalAdoptOf decodes an adopt-external-registry change into the item and
// the source it registers.
func externalAdoptOf(change Change) (exportbundle.Adoption, images.Source, bool) {
	var a exportbundle.Adoption
	var d ExternalRegistryAdoptionData
	if canonical(change.Payload, &a) != nil || change.Expected != 0 || !strictAdoptData(a.Data, &d) || d.Type != "external" {
		return a, images.Source{}, false
	}
	spec := images.OwnSource(d.Spec)
	if spec.Validate() != nil || a.OldID != "external/"+spec.Tenant+"/"+spec.ID {
		return a, images.Source{}, false
	}
	return a, spec, true
}

// externalSpecOf is the source a definition change stands for: a put's own, or
// an adoption's.
func externalSpecOf(change Change) (images.Source, bool) {
	switch change.Action {
	case "put-external-registry":
		var put ExternalRegistryPut
		return put.Spec, canonical(change.Payload, &put) == nil
	case AdoptExternalRegistryAction:
		_, spec, ok := externalAdoptOf(change)
		return spec, ok
	}
	return images.Source{}, false
}

// reduceExternalAdopt is the adopt-external-registry reduction. entries is the
// book as read; the new one is returned through the checkpoint.
func (p Policy) reduceExternalAdopt(s state.State, entries []ExternalRegistryEntry, op UserOperation) (map[string][]byte, state.Code) {
	a, spec, ok := externalAdoptOf(op.Change)
	if !ok {
		return nil, state.Invalid
	}
	if refused, code := checkedAdoption(a, "registries"); code != state.Applied {
		return refused, code
	}
	for _, e := range entries {
		if e.Spec.Tenant == spec.Tenant && e.Spec.ID == spec.ID {
			if e.Adopted != nil && e.Adopted.ExportDigest == a.Digest {
				return state.RefuseCode(AdoptAlready, "adopt registries: "+a.OldID+" is already adopted from this export")
			}
			return state.RefuseCode(AdoptExists, "adopt registries: an external registry "+spec.Tenant+"/"+spec.ID+" already exists")
		}
	}
	if len(entries) >= maxExternalRegistries {
		return state.RefuseCode(AdoptCheckRefused, "adopt registries: the external registries are full")
	}
	if spec.Tenant != "" {
		users, err := p.Catalog(s)
		if err != nil {
			return nil, state.Invalid
		}
		if _, exists := users.Tenant(spec.Tenant); !exists {
			return state.RefuseCode(AdoptCheckRefused, "adopt registries: the tenant "+spec.Tenant+" of "+a.OldID+" is not adopted yet")
		}
	}
	entries = append(entries, ExternalRegistryEntry{Spec: spec, Revision: 1, Definition: op, Origin: op,
		Adopted: &ExternalRegistryAdopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision}})
	writes, code := p.externalRegistryCheckpoint(s, entries)
	if code != state.Applied {
		return state.RefuseCode(AdoptCheckRefused, "adopt registries: "+a.OldID+" does not fit this cluster's registries (authority or repository in use)")
	}
	return writes, code
}

// AdoptedExternalRegistries lists the external registries registered from an
// export, by old ID.
func (p Policy) AdoptedExternalRegistries(s state.State) (map[string]AdoptedItem, error) {
	entries, err := p.ExternalRegistries(s)
	if err != nil {
		return nil, err
	}
	out := map[string]AdoptedItem{}
	for _, e := range entries {
		if e.Adopted != nil && !e.Deleted {
			out[e.Adopted.OldID] = AdoptedItem{Digest: e.Adopted.ExportDigest, NewID: e.Spec.Tenant + "/" + e.Spec.ID}
		}
	}
	return out, nil
}
