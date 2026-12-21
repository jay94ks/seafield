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
	a, d, err := vaultAdoptionOf(change)
	if err != nil || change.Expected != 0 {
		return v, nil, state.Invalid
	}
	kind := map[string]string{AdoptGroupAction: "group", AdoptSecretAction: "secrets"}[change.Action]
	if a.Kind != kind {
		return refuse(AdoptUnknownKind, "adopt "+kind+": the item is of kind "+a.Kind)
	}
	if a.OldID == "" || a.Digest == "" || exportbundle.AdoptionDigest(a) != a.Digest {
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
	if kind == "group" && d.Parent == "" {
		tree, err = tree.AdoptRoot(c, change.Principal, obj, adoption)
	} else {
		tree, err = tree.Adopt(c, change.Principal, obj, adoption)
	}
	switch {
	case err == nil:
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
