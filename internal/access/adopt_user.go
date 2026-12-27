// SPDX-License-Identifier: Apache-2.0

package access

import (
	"errors"
	"slices"
	"strings"
)

// UserMembershipAdoption is a tenant membership an exported account carries.
type UserMembershipAdoption struct {
	Tenant  string
	Role    Role
	Enabled bool
}

// UserAdoption is the Data of an exported account (next-version/adopt-command.md):
// the account whole, its credentials' public records whole and its memberships.
// Revisions, sessions, recovery requests and the primary-seen flag are not
// carried; the new cluster counts its own.
type UserAdoption struct {
	ID, Username   string
	Enabled        bool
	SystemAdmin    bool
	AutomationOnly bool `json:",omitempty"`
	Operations     []string
	Credentials    []Credential
	Memberships    []UserMembershipAdoption `json:",omitempty"`
}

// AdoptStatusOfUser says what the catalog holds for account id: "none", "same"
// (adopted from this export digest) or "other".
func (c Catalog) AdoptStatusOfUser(id, digest string) string {
	u, ok := c.users[id]
	switch {
	case !ok:
		return "none"
	case u.Adopted != nil && u.Adopted.ExportDigest == digest:
		return "same"
	}
	return "other"
}

// AdoptedUsers lists the accounts registered from an export, by ID.
func (c Catalog) AdoptedUsers() []User {
	var out []User
	for _, u := range c.users {
		if u.Adopted != nil {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b User) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// UsernameTaken reports whether another account than id uses the name.
func (c Catalog) UsernameTaken(id, name string) bool {
	for k, u := range c.users {
		if k != id && u.Username == name {
			return true
		}
	}
	return false
}

// AdoptUser registers an exported account with its credentials and memberships
// as they were. It never replaces an account (ErrConflict) and never takes a
// name another account uses (ErrConflict). The credentials keep their verifier
// references; the verifier records come apart, from the sealed export
// (adopt-credential), so until then a password or token login of the account
// finds no record and is refused. The caller checks that every tenant the
// account or its credentials name exists.
func (c Catalog) AdoptUser(actor string, d UserAdoption, from Adopted) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	u := User{ID: d.ID, Username: d.Username, Enabled: d.Enabled, SystemAdmin: d.SystemAdmin, AutomationOnly: d.AutomationOnly, Operations: d.Operations, Credentials: d.Credentials}
	if from.ExportDigest == "" || len(c.users) >= maxRecords || len(d.Memberships) > maxRecords || !validUser(u) || !c.freshRevisions(u) || !c.recoveryAllowed(u) {
		return c, ErrInvalid
	}
	if _, ok := c.users[u.ID]; ok || c.UsernameTaken(u.ID, u.Username) {
		return c, ErrConflict
	}
	if c.UserIDRetired(u.ID) {
		return c, ErrUserIDRetired
	}
	seen := map[string]bool{}
	for _, m := range d.Memberships {
		if _, ok := c.tenants[m.Tenant]; !ok || m.Role != Manager && m.Role != Viewer || seen[m.Tenant] || len(c.members)+len(d.Memberships) > maxRecords {
			return c, ErrInvalid
		}
		seen[m.Tenant] = true
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	u.Revision = n.revision
	u.Credentials = ownCredentials(u.Credentials)
	u.Operations = slices.Clone(u.Operations)
	slices.Sort(u.Operations)
	n.stampRevisions(User{}, false, &u)
	u.PrimarySeen = c.primarySeen(User{}, u)
	from.Left, from.Members = n.revision, len(d.Memberships)
	u.Adopted = &from
	n.users[u.ID] = u
	for _, m := range d.Memberships {
		n.members[memberKey(m.Tenant, u.ID)] = Membership{Tenant: m.Tenant, User: u.ID, Role: m.Role, Enabled: m.Enabled, Revision: n.revision}
	}
	if n.ValidateNodeCLI() != nil {
		return c, ErrDenied
	}
	return n, nil
}

var (
	// ErrChangedHere: the account or one of its memberships was changed in this
	// cluster after it was adopted, so an export does not replace or take it back.
	ErrChangedHere = errors.New("the account was changed in this cluster after it was adopted")
	// ErrNotAdopted: the account is not the one the export's digest names.
	ErrNotAdopted = errors.New("the account is not adopted from the export it should replace")
	// ErrOlderExport: the export is older than the one the account was adopted from.
	ErrOlderExport = errors.New("the export is older than the one the account was adopted from")
)

// adoptedAsLeft reports whether the account and its memberships are as the
// adoption or the last replacement left them.
func (c Catalog) adoptedAsLeft(u User) bool {
	if u.Adopted == nil || u.Adopted.Left == 0 || u.Revision != u.Adopted.Left {
		return false
	}
	members := 0
	for _, m := range c.members {
		if m.User != u.ID {
			continue
		}
		if m.Revision != u.Adopted.Left {
			return false
		}
		members++
	}
	return members == u.Adopted.Members
}

// AdoptedUserChangedHere says whether account id was adopted from an export and
// changed in this cluster since.
func (c Catalog) AdoptedUserChangedHere(id string) bool {
	u, ok := c.users[id]
	return ok && u.Adopted != nil && !c.adoptedAsLeft(u)
}

// ReplaceAdoptedUser replaces the account an export registered with the same
// account of a later export. replaces is the digest it was adopted from; the
// account and its memberships must be as that adoption left them. It validates
// the new content as AdoptUser does, keeps what this cluster owns (sessions,
// revocations that still apply) and lets the per-credential revisions decide
// whose sessions end: a changed or removed credential ends its own, a changed
// name, enabled flag, administrator flag, operations or scope ends all. The last
// enabled administrator is not turned off or demoted.
func (c Catalog) ReplaceAdoptedUser(actor string, d UserAdoption, replaces string, from Adopted) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	old, ok := c.users[d.ID]
	if !ok || old.Adopted == nil || old.Adopted.ExportDigest != replaces {
		return c, ErrNotAdopted
	}
	if from.OldRevision < old.Adopted.OldRevision {
		return c, ErrOlderExport
	}
	if !c.adoptedAsLeft(old) {
		return c, ErrChangedHere
	}
	u := User{ID: d.ID, Username: d.Username, Enabled: d.Enabled, SystemAdmin: d.SystemAdmin, AutomationOnly: d.AutomationOnly, Operations: d.Operations, Credentials: d.Credentials}
	if from.ExportDigest == "" || len(d.Memberships) > maxRecords || !validUser(u) || !c.freshRevisions(u) || !c.recoveryAllowed(u) {
		return c, ErrInvalid
	}
	if c.UsernameTaken(u.ID, u.Username) {
		return c, ErrConflict
	}
	if old.Enabled && old.SystemAdmin && (!u.Enabled || !u.SystemAdmin) && c.enabledAdmins() < 2 {
		return c, ErrDenied
	}
	seen := map[string]bool{}
	for _, m := range d.Memberships {
		if _, ok := c.tenants[m.Tenant]; !ok || m.Role != Manager && m.Role != Viewer || seen[m.Tenant] {
			return c, ErrInvalid
		}
		seen[m.Tenant] = true
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	u.Revision = n.revision
	u.Credentials = ownCredentials(u.Credentials)
	u.Operations = slices.Clone(u.Operations)
	slices.Sort(u.Operations)
	n.stampRevisions(old, true, &u)
	u.PrimarySeen = c.primarySeen(old, u)
	from.Left, from.Members = n.revision, len(d.Memberships)
	u.Adopted = &from
	n.users[u.ID] = u
	for k, m := range n.members {
		if m.User == u.ID {
			delete(n.members, k)
		}
	}
	for _, m := range d.Memberships {
		n.members[memberKey(m.Tenant, u.ID)] = Membership{Tenant: m.Tenant, User: u.ID, Role: m.Role, Enabled: m.Enabled, Revision: n.revision}
	}
	// A new account (auth) revision invalidates every prior signed session; only
	// then are that account's revocation tombstones reclaimed (as putUser does).
	if n.authRevision(u) != c.authRevision(old) {
		for id, r := range n.revocations {
			if r.User == u.ID {
				delete(n.revocations, id)
			}
		}
	}
	if n.ValidateNodeCLI() != nil {
		return c, ErrDenied
	}
	return n, nil
}

// RemoveAdoptedUser takes back an account an export registered that the later
// export does not carry, as DeleteUser does (memberships, revocations and volume
// file grants go; the ID stays as a tombstone) but without turning it off first.
// It needs the account and its memberships as the adoption left them, never
// removes the account that acts, and keeps the last enabled administrator.
func (c Catalog) RemoveAdoptedUser(actor, id, replaces string) (Catalog, error) {
	if !c.SystemAllowed(actor) || actor == id {
		return c, ErrDenied
	}
	u, ok := c.users[id]
	if !ok || u.Adopted == nil || u.Adopted.ExportDigest != replaces {
		return c, ErrNotAdopted
	}
	if !c.adoptedAsLeft(u) {
		return c, ErrChangedHere
	}
	if u.Enabled && u.SystemAdmin && c.enabledAdmins() < 2 {
		return c, ErrDenied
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

func (c Catalog) enabledAdmins() int {
	n := 0
	for _, v := range c.users {
		if v.Enabled && v.SystemAdmin {
			n++
		}
	}
	return n
}
