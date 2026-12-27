// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"maps"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/secrets"
)

// AdoptGroupAction and AdoptSecretAction register a secret group, or the
// object (not the value) of a secret, from an old cluster's export under its
// old ID. A builtin secret's value follows through the ordinary value write,
// so the object waits as ReferencePending until then.
const (
	AdoptGroupAction  = "adopt-group"
	AdoptSecretAction = "adopt-secret"
)

// VaultAdoption is the Data of a group or secret item. Order is a group's
// children in their old order; Keys the key names of a secret (its Reference,
// when given, is an external provider's published reference).
type VaultAdoption struct {
	Realm, ID, Parent string
	Kind              string
	ACL               secrets.ACL
	Keys              []string           `json:",omitempty"`
	Order             []string           `json:",omitempty"`
	Reference         *secrets.Reference `json:",omitempty"`
}

// vaultAdoptionOf decodes the item and its strict Data; adoptVault checks the
// kind against the action.
func vaultAdoptionOf(change Change) (exportbundle.Adoption, VaultAdoption, error) {
	var a exportbundle.Adoption
	var d VaultAdoption
	if canonical(change.Payload, &a) != nil || !strictAdoptData(a.Data, &d) {
		return a, d, ErrCatalog
	}
	return a, d, nil
}

// adoptVault reduces adopt-group and adopt-secret on vault v. Refusals carry a
// closed code and no value; the leader's log has no more than the reducer's
// reason, which names the object and never a value.
func (p Policy) adoptVault(c access.Catalog, v Vault, change Change) (Vault, map[string][]byte, state.Code) {
	refuse := func(code, reason string) (Vault, map[string][]byte, state.Code) {
		w, rc := state.RefuseCode(code, reason)
		return v, w, rc
	}
	kind := map[string]string{AdoptGroupAction: "group", AdoptSecretAction: "secrets"}[change.Action]
	var head exportbundle.Adoption
	if canonical(change.Payload, &head) == nil && head.Replaces != "" && len(head.Data) == 0 && change.Expected == 0 {
		return p.removeAdoptedVault(c, v, change, head, kind)
	}
	a, d, err := vaultAdoptionOf(change)
	if err != nil || change.Expected != 0 {
		return v, nil, state.Invalid
	}
	if a.Kind != kind {
		return refuse(AdoptUnknownKind, "adopt "+kind+": the item is of kind "+a.Kind)
	}
	if kind == "secrets" {
		// The command goes out without the boxes: they are sealed values and
		// stay out of the Raft log. The digest covers them, so it is recorded as
		// sent; the voter that writes the value recomputes it over the data and
		// the boxes it is given and refuses unless it is this one.
		if len(a.Boxes) != 0 {
			return refuse(AdoptDigestMismatch, "adopt secrets: the command must not carry the sealed boxes")
		}
		if a.OldID == "" || len(a.Digest) != 64 {
			return refuse(AdoptDigestMismatch, "adopt secrets: the item carries no digest")
		}
		// A tagged item's digest does not cover the boxes, so it can be checked
		// here: the data and the content tag give exactly this digest.
		if a.Tag != "" && exportbundle.AdoptionDigest(a) != a.Digest {
			return refuse(AdoptDigestMismatch, "adopt secrets: the item does not match its digest")
		}
	} else if a.OldID == "" || a.Digest == "" || exportbundle.AdoptionDigest(a) != a.Digest {
		return refuse(AdoptDigestMismatch, "adopt "+kind+": the item does not match its digest")
	}
	if a.OldID != d.Realm+"/"+d.ID || d.Kind != map[string]string{"group": "group", "secrets": "secret"}[kind] {
		return refuse(AdoptDigestMismatch, "adopt "+kind+": the item's data is not "+a.OldID)
	}
	for _, t := range d.ACL.TenantGrants {
		if _, ok := c.Tenant(t); !ok {
			return refuse(AdoptCheckRefused, "adopt "+kind+": "+a.OldID+" grants the tenant "+t+", which is not in the cluster")
		}
	}
	adoption := secrets.Adoption{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision, Order: d.Order}
	obj := secrets.Object{ID: d.ID, Parent: d.Parent, Kind: secrets.Group, ACL: d.ACL}
	if kind == "secrets" {
		obj.Kind = secrets.Secret
		obj.Reference = secrets.Reference{Keys: d.Keys}
		if d.Reference != nil {
			obj.Reference = *d.Reference
		} else if len(d.Keys) == 0 {
			return refuse(AdoptDigestMismatch, "adopt secrets: "+a.OldID+" names no keys")
		}
	}
	tree, exists := v.Trees[d.Realm]
	if !exists {
		// The realm's tree is made by its root group, which carries the root's ID.
		if kind != "group" || d.Parent != "" {
			return refuse(AdoptCheckRefused, "adopt "+kind+": "+a.OldID+": the realm has no vault tree; adopt its root group first")
		}
		if len(v.Trees) >= 256 {
			return refuse(AdoptCheckRefused, "adopt group: the vault already has 256 realm trees")
		}
		if d.Realm != "" && c.Authorize(change.Principal, d.Realm, access.ManageSecrets, "") != nil || d.Realm == "" && !c.SystemAllowed(change.Principal) {
			return v, nil, state.Forbidden
		}
		if tree, err = secrets.NewTree(p.Cluster, d.Realm, d.ID); err != nil {
			return refuse(AdoptCheckRefused, "adopt group: "+a.OldID+" is not a valid realm root")
		}
	}
	switch {
	case a.Replaces != "":
		if !exists {
			return refuse(AdoptCheckRefused, "adopt "+kind+": "+a.OldID+" names an adoption it replaces, but the vault has no such realm")
		}
		tree, err = tree.ReplaceAdopted(c, change.Principal, obj, adoption, a.Replaces)
	case kind == "group" && d.Parent == "":
		tree, err = tree.AdoptRoot(c, change.Principal, obj, adoption)
	default:
		tree, err = tree.Adopt(c, change.Principal, obj, adoption)
	}
	switch {
	case err == nil:
	case a.Replaces != "":
		return refuse(replaceVaultCode(err), "adopt "+kind+": "+a.OldID+": "+replaceVaultReason(err))
	case errors.Is(err, access.ErrDenied):
		return v, nil, state.Forbidden
	case errors.Is(err, secrets.ErrAdoptAlready):
		return refuse(AdoptAlready, "adopt "+kind+": "+a.OldID+" is already adopted from this export")
	case errors.Is(err, secrets.ErrAdoptExists):
		return refuse(AdoptExists, "adopt "+kind+": an object "+d.ID+" already exists")
	case errors.Is(err, secrets.ErrAdoptParent):
		return refuse(AdoptCheckRefused, "adopt "+kind+": "+a.OldID+": the parent group "+d.Parent+" is not adopted yet")
	case errors.Is(err, secrets.ErrAdoptOrder):
		return refuse(AdoptCheckRefused, "adopt "+kind+": "+a.OldID+" is not in its parent's old order")
	default:
		return refuse(AdoptCheckRefused, "adopt "+kind+": the vault refused "+a.OldID)
	}
	trees := make(map[string]secrets.Tree, len(v.Trees)+1)
	for k, t := range v.Trees {
		trees[k] = t
	}
	trees[d.Realm] = tree
	v.Trees = trees
	return v, nil, state.Applied
}

// AdoptedVault lists the groups and secrets adopted into the vault's trees,
// by old ID; a secret counts once its value is published.
func (p Policy) AdoptedVault(s state.State, kind string) (map[string]AdoptedItem, error) {
	out := map[string]AdoptedItem{}
	if kind != "group" && kind != "secrets" {
		return out, nil
	}
	v, err := p.Vault(s)
	if err != nil {
		return nil, err
	}
	for _, realm := range slices.Sorted(maps.Keys(v.Trees)) {
		for oldID, o := range v.Trees[realm].Adopted() {
			if (o.Kind == secrets.Group) == (kind == "group") {
				out[oldID] = AdoptedItem{Digest: o.Adopted.ExportDigest, NewID: realm + "/" + o.ID}
			}
		}
	}
	return out, nil
}

// replaceVaultCode and replaceVaultReason name why a replacement or removal of
// an adopted vault object is refused; the reasons name the object, never a value.
func replaceVaultCode(err error) string {
	if errors.Is(err, secrets.ErrAdoptAlready) {
		return AdoptAlready
	}
	return AdoptCheckRefused
}

func replaceVaultReason(err error) string {
	switch {
	case errors.Is(err, secrets.ErrAdoptAlready):
		return "it is already adopted from this export"
	case errors.Is(err, secrets.ErrAdoptNotReplaced):
		return "it does not replace the adoption recorded for it"
	case errors.Is(err, secrets.ErrAdoptUnfinished):
		return "the value of an earlier export is written but its record was not moved: run the import of that export again to the end first"
	case errors.Is(err, secrets.ErrAdoptChangedHere):
		return "it was changed in this cluster since it was adopted"
	case errors.Is(err, secrets.ErrAdoptOlder):
		return "the export is older than the adopted one"
	case errors.Is(err, secrets.ErrAdoptMoved):
		return "the later export puts it in another group"
	case errors.Is(err, secrets.ErrAdoptValueFirst):
		return "the value of the later export is not written yet"
	case errors.Is(err, access.ErrDenied):
		return "the account may not manage this vault"
	}
	return "the vault refused it (a group that still holds objects, or one with a write under way, is not taken away)"
}

// removeAdoptedVault takes away an adopted group or secret the later export no
// longer carries (empty Data, Replaces set).
func (p Policy) removeAdoptedVault(c access.Catalog, v Vault, change Change, a exportbundle.Adoption, kind string) (Vault, map[string][]byte, state.Code) {
	refuse := func(code, reason string) (Vault, map[string][]byte, state.Code) {
		w, rc := state.RefuseCode(code, reason)
		return v, w, rc
	}
	if a.Kind != kind {
		return refuse(AdoptUnknownKind, "adopt "+kind+": the item is of kind "+a.Kind)
	}
	if a.OldID == "" || len(a.Replaces) != 64 {
		return refuse(AdoptDigestMismatch, "adopt "+kind+": the removal of "+a.OldID+" names no adoption it replaces")
	}
	for realm, tree := range v.Trees {
		o, ok := tree.AdoptedObject(a.OldID)
		if !ok {
			continue
		}
		if (o.Kind == secrets.Group) != (kind == "group") {
			return refuse(AdoptUnknownKind, "adopt "+kind+": "+a.OldID+" was adopted as another kind")
		}
		oldRevision := o.Adopted.OldRevision
		next, err := tree.RemoveAdopted(c, change.Principal, o.ID, a.Replaces, oldRevision, v.Approvals)
		if err != nil {
			if errors.Is(err, access.ErrDenied) {
				return v, nil, state.Forbidden
			}
			return refuse(AdoptCheckRefused, "adopt "+kind+": "+a.OldID+" is not taken away: "+replaceVaultReason(err))
		}
		trees := make(map[string]secrets.Tree, len(v.Trees))
		for k, t := range v.Trees {
			trees[k] = t
		}
		trees[realm] = next
		v.Trees = trees
		return v, nil, state.Applied
	}
	return refuse(AdoptCheckRefused, "adopt "+kind+": "+a.OldID+" names an adoption it replaces, but none is recorded")
}
