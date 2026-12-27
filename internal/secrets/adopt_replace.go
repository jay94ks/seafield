// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"errors"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
)

// The second import of an adopted group or secret (next-version, A352): a later
// export that carries it differently replaces what the first one made, and one
// that no longer carries it takes it away, only while nobody changed it here.
// "Changed here" is judged from the tree alone:
//   - a secret is as the adoption left it when its revision is the one the
//     adoption's own value write published (the write named by the adopted digest;
//     for an external reference, the revision it was adopted at), or, once the
//     replacing export's value is written, when the only write since is that
//     value's: the write named by the new digest, prepared against the revision
//     the adoption left and published as the object's current revision;
//   - a group is as the adoption left it when its access list is the one it was
//     adopted with (its revision moves with every child, so it says nothing).
var (
	// ErrAdoptNotReplaced: the object is not the adoption the request replaces.
	ErrAdoptNotReplaced = errors.New("secrets: the object was not adopted from the export the request replaces")
	// ErrAdoptChangedHere: somebody changed the object here since it was adopted.
	ErrAdoptChangedHere = errors.New("secrets: the object was changed here since it was adopted")
	// ErrAdoptUnfinished: the value of another export is written, but its record
	// was not moved yet; that import has to be run again to the end first.
	ErrAdoptUnfinished = errors.New("secrets: the value of another export is already written for this object but its record was not moved: run that export's import again to the end first")
	// ErrAdoptOlder: the export is older than the adoption it would replace.
	ErrAdoptOlder = errors.New("secrets: the export is older than the adopted one")
	// ErrAdoptMoved: the object is in another group in the later export.
	ErrAdoptMoved = errors.New("secrets: the later export puts the object in another group")
	// ErrAdoptValueFirst: the replacing value is not written yet.
	ErrAdoptValueFirst = errors.New("secrets: the value of the later export is not written yet")
)

// AdoptWriteID is the id of the value write of an export item: fixed by the
// item's digest, so a run again continues the same write.
func AdoptWriteID(digest string) string {
	return "adopt-" + digest[:min(32, len(digest))]
}

// adoptionLeft is the revision the adoption left the secret o at: the later of
// the revision its record was made or moved at and what its own value write
// published.
func (t Tree) adoptionLeft(o Object) uint64 {
	left := o.Adopted.AtRevision
	if w, ok := t.writes[AdoptWriteID(o.Adopted.ExportDigest)]; ok && w.PublishedRevision > left && w.Request.Object == o.ID && w.Generation == o.Generation {
		// The value of the first adoption is published after its record was
		// made; the record of a replacement moves after its value.
		left = w.PublishedRevision
	}
	return left
}

// writtenBy says the secret's value is the one the write newID published
// against the revision left.
func (t Tree) writtenBy(o Object, newID string, left uint64) bool {
	w, ok := t.writes[newID]
	return ok && w.PublishedRevision != 0 && w.Request.Object == o.ID && w.Generation == o.Generation && w.ExpectedObjectRevision == left && o.Revision == w.PublishedRevision
}

// asLeft says whether the adopted object o is as its adoption left it, or, for
// a secret whose replacing value (write newID) is already published, as that
// write left it.
func (t Tree) asLeft(o Object, newID string) (valueWritten, ok bool) {
	if o.Adopted == nil || o.Status == Revoking || o.Status == Retired {
		return false, false
	}
	if o.Kind == Group {
		return false, o.Adopted.ACL != nil && o.PendingWrite == "" && o.PasswordChange == "" && sameACL(o.ACL, *o.Adopted.ACL)
	}
	if o.PendingWrite != "" && o.PendingWrite != newID {
		return false, false
	}
	left := t.adoptionLeft(o)
	switch {
	case o.PendingWrite == "" && o.Revision == left:
		return false, true
	case newID != "" && t.writtenBy(o, newID, left):
		return true, true
	}
	return false, false
}

// notLeft says why the adopted object o is not as its adoption left it: the
// value of another export (one whose write is not the adoption's own) is the
// object's current one, or somebody changed it here.
func (t Tree) notLeft(o Object) error {
	if o.Adopted != nil && o.Kind == Secret && o.PendingWrite == "" {
		for id, w := range t.writes {
			if strings.HasPrefix(id, "adopt-") && id != AdoptWriteID(o.Adopted.ExportDigest) && w.Request.Object == o.ID && w.Generation == o.Generation && w.PublishedRevision != 0 && o.Revision == w.PublishedRevision && w.ExpectedObjectRevision == t.adoptionLeft(o) {
				return ErrAdoptUnfinished
			}
		}
	}
	return ErrAdoptChangedHere
}

func sameACL(a, b ACL) bool {
	x, err1 := canonicalACL(a)
	y, err2 := canonicalACL(b)
	return err1 == nil && err2 == nil && slices.Equal(x.Users, y.Users) && slices.Equal(x.Services, y.Services) && slices.Equal(x.DenyUsers, y.DenyUsers) && slices.Equal(x.DenyServices, y.DenyServices) && slices.Equal(x.TenantGrants, y.TenantGrants) && x.RegistryShared == y.RegistryShared
}

// ReplaceAdopted takes the changed export's item o (with its provenance a) over
// the adopted object of the same ID that replaces names. For a builtin secret
// its value has to be written first (ErrAdoptValueFirst): the value write named
// by a's digest, published against the revision the adoption left; the record
// moves last. An external reference secret takes its new reference without a
// value write. A refusal changes nothing.
func (t Tree) ReplaceAdopted(c access.Catalog, actor string, o Object, a Adoption, replaces string) (Tree, error) {
	if !t.managed(c, actor) {
		return t, access.ErrDenied
	}
	cur, ok := t.objects[o.ID]
	if !ok || cur.Adopted == nil || cur.Adopted.ExportDigest != replaces || cur.Kind != o.Kind {
		if ok && cur.Adopted != nil && cur.Adopted.ExportDigest == a.ExportDigest {
			return t, ErrAdoptAlready
		}
		return t, ErrAdoptNotReplaced
	}
	if !a.valid(o) || cur.Adopted.OldID != a.OldID {
		return t, ErrPolicy
	}
	if a.OldRevision < cur.Adopted.OldRevision {
		return t, ErrAdoptOlder
	}
	if o.Parent != cur.Parent {
		return t, ErrAdoptMoved
	}
	written, left := t.asLeft(cur, AdoptWriteID(a.ExportDigest))
	if !left {
		return t, t.notLeft(cur)
	}
	acl, err := t.adoptACL(o)
	if err != nil {
		return t, err
	}
	n, err := t.clone()
	if err != nil {
		return t, err
	}
	next := ownObject(cur)
	next.ACL = acl
	if o.Kind == Secret {
		ref := o.Reference
		if ref.Profile == "" {
			ref.Profile = BuiltinProfile
		}
		if ref.Profile == BuiltinProfile && ref.Object == "" {
			ref.Object = o.ID
		}
		if ref, err = referenceShape(ref); err != nil {
			return t, err
		}
		if ref.Profile == BuiltinProfile {
			// The value is the cluster's own write: it has to be there, with these keys.
			if ref.Object != o.ID || ref.Revision != 0 {
				return t, ErrPolicy
			}
			if !written {
				return t, ErrAdoptValueFirst
			}
			if !slices.Equal(next.Reference.Keys, sortedKeys(ref.Keys)) {
				return t, ErrPolicy
			}
		} else {
			if ref.Revision == 0 {
				return t, ErrPolicy
			}
			next.Reference = ref
			next.Status = Active
		}
	}
	a.Order = slices.Clone(a.Order)
	a.AtRevision = n.revision
	acl2 := ownACL(acl)
	a.ACL = &acl2
	next.Adopted = &a
	next.PolicyRevision = n.revision
	next.Revision = n.revision
	if o.Kind == Group {
		next.Entries = reorder(next.Entries, a.Order)
	}
	n.objects[next.ID] = next
	return n, nil
}

func sortedKeys(keys []string) []string {
	out := slices.Clone(keys)
	slices.Sort(out)
	return out
}

// reorder puts the entries the order lists first, in that order, and the others
// after them as they were.
func reorder(entries, order []string) []string {
	var listed, rest []string
	for _, id := range order {
		if slices.Contains(entries, id) {
			listed = append(listed, id)
		}
	}
	for _, id := range entries {
		if !slices.Contains(order, id) {
			rest = append(rest, id)
		}
	}
	return append(listed, rest...)
}

// RemoveAdopted takes away the adopted object id that replaces names, the way
// Retire does (the object is retired and leaves its parent), while it is as its
// adoption left it, has no child, no write under way and no live reference. The
// provider's data stays: destroying it is a separate operation.
func (t Tree) RemoveAdopted(c access.Catalog, actor, id, replaces string, oldRevision uint64, a Approvals) (Tree, error) {
	if !t.managed(c, actor) {
		return t, access.ErrDenied
	}
	o, ok := t.objects[id]
	if !ok || o.Adopted == nil || o.Adopted.ExportDigest != replaces {
		return t, ErrAdoptNotReplaced
	}
	if oldRevision < o.Adopted.OldRevision {
		return t, ErrAdoptOlder
	}
	if _, left := t.asLeft(o, ""); !left {
		return t, t.notLeft(o)
	}
	if id == t.root || len(o.Entries) > 0 || a.LiveReferences(t, id, o.Generation) != 0 {
		return t, ErrPolicy
	}
	for _, w := range t.writes {
		if w.Request.Object == id && !writeTerminal(w) {
			return t, ErrPolicy
		}
	}
	n, err := t.clone()
	if err != nil {
		return t, err
	}
	o = ownObject(o)
	o.Status = Retired
	o.Revision, o.PolicyRevision = n.revision, n.revision
	n.objects[id] = o
	parent := ownObject(n.objects[o.Parent])
	index := slices.Index(parent.Entries, id)
	if index < 0 {
		return t, ErrPolicy
	}
	parent.Entries = append(parent.Entries[:index], parent.Entries[index+1:]...)
	parent.Revision = n.revision
	n.objects[parent.ID] = parent
	return n, nil
}

// AdoptedObject finds the object adopted under the old ID, a secret still
// waiting for its value included (Adopted lists only the ones with a value).
func (t Tree) AdoptedObject(oldID string) (Object, bool) {
	for _, o := range t.objects {
		if o.Adopted != nil && o.Status != Retired && o.Adopted.OldID == oldID {
			return ownObject(o), true
		}
	}
	return Object{}, false
}
