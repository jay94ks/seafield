// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"encoding/hex"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
)

// Adoption is where an object registered from an old cluster's export came
// from: the export item's digest, its old ID and the revision it had there.
// A group also keeps its children's old order, which the importer's children
// (adopted in any order) are put back into.
type Adoption struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	Order        []string `json:",omitempty"`
	// AtRevision is the object's revision when it was adopted (an external
	// reference secret is then Active and nothing but a person changes it) and
	// ACL the access list it was adopted with (a group changes revision with
	// every child): what "as the adoption left it" is compared with when a later
	// export takes it over (adopt_replace.go).
	AtRevision uint64 `json:",omitempty"`
	ACL        *ACL   `json:",omitempty"`
}

func (a Adoption) valid(o Object) bool {
	raw, err := hex.DecodeString(a.ExportDigest)
	if err != nil || len(raw) != 32 || a.OldID == "" || len(a.OldID) > 256 || len(a.Order) > maxObjects || len(a.Order) > 0 && o.Kind != Group {
		return false
	}
	seen := map[string]bool{}
	for _, id := range a.Order {
		if !identifier(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// Adopt errors. They are distinct from ErrPolicy so the caller can answer each
// with its own closed code; none carries a value.
var (
	// ErrAdoptExists: the ID is taken by an object this export did not make.
	ErrAdoptExists = errors.New("secrets: an object of that ID exists and was not adopted from this export")
	// ErrAdoptAlready: the same export item was adopted before; nothing changes.
	ErrAdoptAlready = errors.New("secrets: this export item is already adopted")
	// ErrAdoptParent: the parent group is missing or not Active.
	ErrAdoptParent = errors.New("secrets: the parent group is not there")
	// ErrAdoptOrder: the parent's old order does not list this child.
	ErrAdoptOrder = errors.New("secrets: the parent's old order does not list this object")
)

// AdoptStatus says what the tree holds for ID: "none", "same" (adopted from
// exportDigest) or "other" (an object that is not that adoption).
func (t Tree) AdoptStatus(id, exportDigest string) string {
	o, ok := t.objects[id]
	switch {
	case !ok:
		return "none"
	case o.Adopted != nil && o.Adopted.ExportDigest == exportDigest:
		return "same"
	}
	return "other"
}

// Adopted lists the adopted objects by old ID. A secret counts only once its
// value is published (Active), so an import that stopped between the object
// and its value is retried for the value.
func (t Tree) Adopted() map[string]Object {
	out := map[string]Object{}
	for _, o := range t.objects {
		if o.Adopted == nil || o.Status == Retired || o.Kind == Secret && o.Status != Active {
			continue
		}
		out[o.Adopted.OldID] = ownObject(o)
	}
	return out
}

func (t Tree) adoptACL(o Object) (ACL, error) {
	a, err := canonicalACL(o.ACL)
	if err != nil {
		return a, err
	}
	// The same shapes DecodeTree allows; no tenant's existence is checked here.
	if len(a.TenantGrants) > 0 && (t.tenant != "" || o.ID != t.root) || a.RegistryShared && (t.tenant != "" || o.Kind != Group) {
		return a, ErrPolicy
	}
	return a, nil
}

// AdoptRoot registers the realm's root group from an export: the tree already
// has a root of that ID (made by NewTree), and it gets the old ACL and
// provenance. The root is not a created object, so there is no parent.
func (t Tree) AdoptRoot(c access.Catalog, actor string, o Object, a Adoption) (Tree, error) {
	if !t.managed(c, actor) {
		return t, access.ErrDenied
	}
	root := t.objects[t.root]
	if o.Kind != Group || o.Parent != "" || o.ID != t.root || !a.valid(o) {
		return t, ErrPolicy
	}
	if root.Adopted != nil {
		if root.Adopted.ExportDigest == a.ExportDigest {
			return t, ErrAdoptAlready
		}
		return t, ErrAdoptExists
	}
	acl, err := t.adoptACL(o)
	if err != nil {
		return t, err
	}
	n, err := t.clone()
	if err != nil {
		return t, err
	}
	root = ownObject(root)
	root.ACL = acl
	root.Revision = n.revision
	root.PolicyRevision = n.revision
	a.Order = slices.Clone(a.Order)
	a.AtRevision = root.Revision
	rootACL := ownACL(root.ACL)
	a.ACL = &rootACL
	root.Adopted = &a
	n.objects[root.ID] = root
	return n, nil
}

// Adopt registers one object of an export under its old ID. The tree's
// revision is not a condition: the import is idempotent by digest instead.
// The object keeps the old ID, parent, ACL and (for a secret) key names; a
// secret has no value yet (ReferencePending) unless it names an external
// provider's, which the importer carries as a reference. A child is put where
// its parent's old order lists it among the siblings already adopted.
func (t Tree) Adopt(c access.Catalog, actor string, o Object, a Adoption) (Tree, error) {
	if !t.managed(c, actor) {
		return t, access.ErrDenied
	}
	if !identifier(o.ID) || !identifier(o.Parent) || o.Kind != Group && o.Kind != Secret || o.Generation != 0 || o.Revision != 0 || o.PolicyRevision != 0 || o.AuthPolicy != 0 || o.Status != "" || len(o.Entries) != 0 || o.Protected || o.VerifierRef != "" || o.VerifierBinding != nil || o.PasswordChange != "" || o.PendingWrite != "" || o.MaxApprovalAge != 0 || o.Adopted != nil || !a.valid(o) || len(t.objects) >= maxObjects {
		return t, ErrPolicy
	}
	switch t.AdoptStatus(o.ID, a.ExportDigest) {
	case "same":
		return t, ErrAdoptAlready
	case "other":
		return t, ErrAdoptExists
	}
	scope, fresh, err := t.createScope(o)
	if err != nil {
		return t, err
	}
	if fresh || scope != (AppScopeID{}) {
		return t, ErrPolicy // an app's own secret scope is made by the app, not adopted
	}
	parent, ok := t.objects[o.Parent]
	if !ok || parent.Kind != Group || parent.Status != Active {
		return t, ErrAdoptParent
	}
	if parent.Adopted != nil && len(parent.Adopted.Order) > 0 && !slices.Contains(parent.Adopted.Order, o.ID) {
		return t, ErrAdoptOrder
	}
	if o.ACL, err = t.adoptACL(o); err != nil {
		return t, err
	}
	if o.Kind == Secret {
		if o.Reference.Profile == "" {
			o.Reference.Profile = BuiltinProfile
		}
		if o.Reference.Profile == BuiltinProfile && o.Reference.Object == "" {
			o.Reference.Object = o.ID
		}
		if o.Reference, err = referenceShape(o.Reference); err != nil {
			return t, err
		}
		if o.Reference.Profile == BuiltinProfile && (o.Reference.Object != o.ID || o.Reference.Revision != 0) {
			return t, ErrPolicy // a builtin value is written by the cluster, not carried as a reference
		}
	} else if o.Reference.Profile != "" || o.Reference.Object != "" || o.Reference.Revision != 0 || len(o.Reference.Keys) != 0 {
		return t, ErrPolicy
	}
	n, err := t.clone()
	if err != nil {
		return t, err
	}
	o.Generation, o.Revision, o.PolicyRevision = n.revision, n.revision, n.revision
	o.Status = Active
	if o.Kind == Secret && o.Reference.Revision == 0 {
		o.Status = ReferencePending
	}
	a.Order = slices.Clone(a.Order)
	a.AtRevision = o.Revision
	acl := ownACL(o.ACL)
	a.ACL = &acl
	o.Adopted = &a
	n.objects[o.ID] = ownObject(o)
	parent = ownObject(parent)
	parent.Entries = placeInOrder(parent.Entries, parent.Adopted, o.ID)
	parent.Revision = n.revision
	n.objects[parent.ID] = parent
	if _, err = n.path(o.ID); err != nil {
		return t, err
	}
	return n, nil
}

// placeInOrder adds id to entries: after the last earlier sibling of the
// parent's old order that is already there, or first when none is; at the end
// when the parent was not adopted with an order.
func placeInOrder(entries []string, parent *Adoption, id string) []string {
	if parent == nil || len(parent.Order) == 0 {
		return append(entries, id)
	}
	at := 0
	for _, before := range parent.Order[:slices.Index(parent.Order, id)] {
		if i := slices.Index(entries, before); i >= 0 && i+1 > at {
			at = i + 1
		}
	}
	return slices.Insert(entries, at, id)
}
