// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"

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
	Type   string
	Source images.Source
}

// ExternalRegistryAdopted says an entry was registered from an export.
type ExternalRegistryAdopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	// Left is the entry's revision as the adoption (or the last replacement
	// from a later export) left it. An entry whose revision is higher was
	// changed here (put, bind, unbind, delete) and a later export does not
	// overwrite or remove it.
	Left uint64 `json:",omitempty"`
}

// externalAdoptOf decodes an adopt-external-registry change into the item and
// the source it registers.
func externalAdoptOf(change Change) (exportbundle.Adoption, images.Source, bool) {
	var a exportbundle.Adoption
	var d ExternalRegistryAdoptionData
	if canonical(change.Payload, &a) != nil || change.Expected != 0 || !strictAdoptData(a.Data, &d) || d.Type != "external" {
		return a, images.Source{}, false
	}
	spec := images.OwnSource(d.Source)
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
	var item exportbundle.Adoption
	if canonical(op.Change.Payload, &item) == nil && item.Replaces != "" {
		return p.reduceExternalReplace(s, entries, op, item)
	}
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
		Adopted: &ExternalRegistryAdopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Left: 1}})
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

// reduceExternalReplace takes an external registry that a later export carries
// differently (replace: the item has data) or no longer carries (remove: empty
// data) over from the adoption of an earlier export. Only an entry that is as
// the adoption left it (the revision it recorded) and was adopted from the
// digest Replaces names is taken; one changed here, or adopted from another
// export, is refused by name. Its scope (authority and repository) cannot
// change, as for any edit; the reader that was bound drains as for a put.
func (p Policy) reduceExternalReplace(s state.State, entries []ExternalRegistryEntry, op UserOperation, a exportbundle.Adoption) (map[string][]byte, state.Code) {
	if refused, code := checkedAdoption(a, "registries"); code != state.Applied {
		return refused, code
	}
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	i := slices.IndexFunc(entries, func(e ExternalRegistryEntry) bool {
		return e.Adopted != nil && !e.Deleted && e.Adopted.OldID == a.OldID
	})
	if i < 0 {
		return refuse(AdoptCheckRefused, "adopt registries: "+a.OldID+" is not adopted here")
	}
	e := entries[i]
	switch {
	case e.Adopted.ExportDigest == a.Digest && len(a.Data) > 0:
		return refuse(AdoptAlready, "adopt registries: "+a.OldID+" is already adopted from this export")
	case e.Adopted.ExportDigest != a.Replaces:
		return refuse(AdoptCheckRefused, "adopt registries: "+a.OldID+" was adopted from another export than the one it replaces")
	case e.Revision != e.Adopted.Left:
		return refuse(AdoptCheckRefused, "adopt registries: "+a.OldID+" was changed here since it was adopted; it is not overwritten or removed")
	}
	removal := len(a.Data) == 0
	if removal {
		e.Deleted = true
	} else {
		var d ExternalRegistryAdoptionData
		spec := images.Source{}
		if !strictAdoptData(a.Data, &d) || d.Type != "external" {
			return nil, state.Invalid
		}
		spec = images.OwnSource(d.Source)
		if spec.Validate() != nil || a.OldID != "external/"+spec.Tenant+"/"+spec.ID {
			return nil, state.Invalid
		}
		if spec.Authority != e.Spec.Authority || spec.Repository != e.Spec.Repository {
			return refuse(AdoptCheckRefused, "adopt registries: the authority and repository of "+a.OldID+" cannot change; give it a new ID in the old cluster")
		}
		if images.EqualSource(spec, e.Spec) {
			// The same definition under another digest (the old entry's
			// revision moved, e.g. a bind or unbind there): only the record
			// of what was adopted moves. The entry, its reader and its
			// definition stay as they are, so nothing drains here.
			e.Adopted.ExportDigest, e.Adopted.OldRevision = a.Digest, a.OldRevision
			entries[i] = e
			return p.externalRegistryCheckpoint(s, entries)
		}
		e.Spec = spec
		e.Adopted.ExportDigest, e.Adopted.OldRevision = a.Digest, a.OldRevision
	}
	if e.Reader != nil {
		e.Reader.Draining = true
	}
	if !removal {
		e.Definition = op
	}
	e.Origin = op
	e.Revision++
	e.Adopted.Left = e.Revision
	entries[i] = e
	writes, code := p.externalRegistryCheckpoint(s, entries)
	if code != state.Applied {
		return refuse(AdoptCheckRefused, "adopt registries: "+a.OldID+" does not fit this cluster's registries (authority or repository in use)")
	}
	return writes, code
}

// externalAdoptRemoval says an operation is the adoption item of a later export
// that takes an adopted source back (no data, the digest it replaces).
func externalAdoptRemoval(op UserOperation) (exportbundle.Adoption, bool) {
	var a exportbundle.Adoption
	if op.Change.Action != AdoptExternalRegistryAction || canonical(op.Change.Payload, &a) != nil || len(a.Data) != 0 {
		return a, false
	}
	return a, true
}

// externalOriginExpected is the revision an entry's last operation expected:
// an edit expects the revision it replaced, an adoption item (first, replacing
// or removing) expects none because it is matched by the digest it replaces.
func externalOriginExpected(e ExternalRegistryEntry) uint64 {
	if e.Origin.Change.Action == AdoptExternalRegistryAction {
		return 0
	}
	return e.Revision - 1
}
