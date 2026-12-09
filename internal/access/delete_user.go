// SPDX-License-Identifier: Apache-2.0

package access

import (
	"fmt"
	"slices"
	"strings"
)

// Account delete (user account contract (1), "변화의 반영": 계정 삭제; X10
// account-delete-v1). A system administrator deletes an account that is
// already turned off, never their own. One entry removes the account with
// its credentials (recovery card state included), its memberships, its
// session revocations and its volume file grants. Sealed verifiers in the
// builtin vault lose their last name and are pruned like any other.
//
// The name may be used again at once; the ID never: it stays as a tombstone
// (ID only), so a record that still names it (a container's creator, a
// build, an audit line) never belongs to a later account. Tombstones are
// never evicted; when MaxDeletedUsers are kept a delete is refused
// (ErrTombstonesFull).

const MaxDeletedUsers = 4096

var (
	// ErrUserEnabled: an account is turned off before it is deleted.
	ErrUserEnabled = fmt.Errorf("%w: turn the account off before deleting it", ErrConflict)
	// ErrTombstonesFull: the catalog keeps MaxDeletedUsers deleted IDs.
	ErrTombstonesFull = fmt.Errorf("%w: the catalog keeps no more deleted account IDs", ErrInvalid)
	// ErrUserIDRetired: a deleted account's ID is never given to a new one.
	ErrUserIDRetired = fmt.Errorf("%w: the account ID belonged to a deleted account", ErrConflict)
)

// DeletedUser is a deleted account's tombstone: its ID and the revision of
// the entry that deleted it.
type DeletedUser struct {
	ID       string
	Revision uint64
}

func deletedRow(id string) string { return "d/" + id }

// UserIDRetired reports whether id belonged to a deleted account.
func (c Catalog) UserIDRetired(id string) bool {
	_, ok := c.deleted[id]
	return ok
}

// DeletedUsers is the number of tombstones kept.
func (c Catalog) DeletedUsers() int { return len(c.deleted) }

// DeleteUser deletes the turned-off account id at its revision expected.
func (c Catalog) DeleteUser(actor, id string, expected uint64) (Catalog, error) {
	if !c.SystemAllowed(actor) || actor == id {
		return c, ErrDenied
	}
	u, ok := c.users[id]
	if !ok {
		return c, ErrInvalid
	}
	if u.Revision != expected {
		return c, ErrConflict
	}
	if u.Enabled {
		return c, ErrUserEnabled
	}
	if len(c.deleted) >= MaxDeletedUsers {
		return c, ErrTombstonesFull
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	delete(n.users, id)
	for k, m := range n.members {
		if m.User == id {
			delete(n.members, k)
		}
	}
	for k, r := range n.revocations {
		if r.User == id {
			delete(n.revocations, k)
		}
	}
	n.volumeFiles = slices.DeleteFunc(n.volumeFiles, func(g VolumeFileFolderGrant) bool { return g.User == id })
	n.deleted[id] = n.revision
	if n.ValidateNodeCLI() != nil {
		return c, ErrDenied
	}
	return n, nil
}

// deletedRecords is the tombstones in ID order.
func (c Catalog) deletedRecords() []DeletedUser {
	out := make([]DeletedUser, 0, len(c.deleted))
	for id, revision := range c.deleted {
		out = append(out, DeletedUser{ID: id, Revision: revision})
	}
	slices.SortFunc(out, func(a, b DeletedUser) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// loadDeleted checks and installs the tombstones of a record.
func (c *Catalog) loadDeleted(list []DeletedUser) error {
	if len(list) > MaxDeletedUsers {
		return ErrInvalid
	}
	for _, d := range list {
		if !identifier(d.ID) || d.Revision == 0 || d.Revision > c.revision {
			return ErrInvalid
		}
		if _, live := c.users[d.ID]; live {
			return ErrInvalid
		}
		if _, dup := c.deleted[d.ID]; dup {
			return ErrInvalid
		}
		c.deleted[d.ID] = d.Revision
	}
	return nil
}

// UserDelete is delete-user's payload; Expected is the account's revision.
type UserDelete struct {
	User string
}
