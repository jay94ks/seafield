// SPDX-License-Identifier: Apache-2.0

package access

import (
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
