// SPDX-License-Identifier: Apache-2.0

package access

import "slices"

// Per-credential revisions (user account contract (1), "자격 하나의 변경은
// 그것만 끊는다"; X10 account-credential-revisions-v1).
//
// Off (every catalog before the feature): a session carries the account
// Revision, so any change to the account, a credential added or turned off
// included, ends every session of that account. The stored form is exactly
// the old one: no AuthRevision, no Credential.Revision.
//
// On: the first catalog entry that names the feature turns it on
// (WithCredentialRevisions) and it stays on. From then on
//
//   - User.Revision still moves with every change; it is the CAS value
//     every change names as Expected.
//   - User.AuthRevision moves only with a change every session depends on:
//     Username, Enabled, SystemAdmin, Operations, AutomationOnly.
//   - Credential.Revision moves only with that credential (added or any
//     field changed). It is the catalog revision of that change, so within
//     an account it only grows, and a credential deleted and made again
//     under the same ID never matches an older session.
//   - A session carries AuthRevision as AccountRevision and, when issued
//     after the switch, its credential's Revision as CredentialRevision.
//     It is valid while both still match (sessionCredential). A session
//     issued before the switch has CredentialRevision 0 and stays valid
//     while its credential has not changed since (Revision ≤ AccountRevision).

// CredentialRevisions reports whether per-credential revisions are on.
func (c Catalog) CredentialRevisions() bool { return c.credentialRevisions }

// WithCredentialRevisions turns per-credential revisions on, in the same
// entry as the change that carries the feature. It is not a change of its
// own: the catalog revision does not move, and every account starts with
// AuthRevision = Revision and every credential with Revision = its account's
// Revision, so no session issued before is cut. It is a no-op when on.
func (c Catalog) WithCredentialRevisions() Catalog {
	if c.credentialRevisions || c.users == nil {
		return c
	}
	n := c
	n.users = make(map[string]User, len(c.users))
	for id, u := range c.users {
		u.Credentials = ownCredentials(u.Credentials)
		u.Operations = slices.Clone(u.Operations)
		u.AuthRevision = u.Revision
		for i := range u.Credentials {
			u.Credentials[i].Revision = u.Revision
		}
		n.users[id] = u
	}
	n.credentialRevisions = true
	return n
}

// AuthRevision is the revision a session of u carries as AccountRevision:
// AuthRevision when per-credential revisions are on, Revision before.
func (c Catalog) AuthRevision(u User) uint64 { return c.authRevision(u) }

func (c Catalog) authRevision(u User) uint64 {
	if c.credentialRevisions {
		return u.AuthRevision
	}
	return u.Revision
}

// SessionCredentialRevision is what a session newly issued for credential
// of u carries as CredentialRevision: its Revision when per-credential
// revisions are on, 0 before (an old node would refuse the field).
func (c Catalog) SessionCredentialRevision(credential Credential) uint64 {
	if c.credentialRevisions {
		return credential.Revision
	}
	return 0
}

// sessionCredential finds the enabled credential a session of u opened, if
// the session still matches the account and that credential. It does not
// check u.Enabled.
func (c Catalog) sessionCredential(u User, credential string, accountRevision, credentialRevision uint64) (Credential, bool) {
	if c.authRevision(u) != accountRevision || accountRevision == 0 || !c.credentialRevisions && credentialRevision != 0 {
		return Credential{}, false
	}
	for _, v := range u.Credentials {
		if v.ID != credential || !v.Enabled {
			continue
		}
		if c.credentialRevisions && (credentialRevision == 0 && v.Revision > accountRevision || credentialRevision != 0 && v.Revision != credentialRevision) {
			return Credential{}, false
		}
		return v, true
	}
	return Credential{}, false
}

// authFieldsChanged: a change every session of the account depends on.
func authFieldsChanged(old, u User) bool {
	return old.Username != u.Username || old.Enabled != u.Enabled || old.SystemAdmin != u.SystemAdmin ||
		old.AutomationOnly != u.AutomationOnly || (old.Operations == nil) != (u.Operations == nil) || !slices.Equal(old.Operations, u.Operations)
}

// freshRevisions: u names no revision of its own (a caller-supplied
// account or a catalog that has them off).
func (c Catalog) freshRevisions(u User) bool {
	if u.AuthRevision != 0 {
		return false
	}
	for _, v := range u.Credentials {
		if v.Revision != 0 {
			return false
		}
	}
	return true
}

// stampRevisions sets u's AuthRevision and credential Revisions for the
// catalog revision c.revision, u replacing old (existed false: a new
// account). u.Revision is already c.revision. Off, it leaves them 0.
func (c Catalog) stampRevisions(old User, existed bool, u *User) {
	if !c.credentialRevisions {
		return
	}
	u.AuthRevision = c.revision
	if existed && !authFieldsChanged(old, *u) {
		u.AuthRevision = old.AuthRevision
	}
	for i, v := range u.Credentials {
		u.Credentials[i].Revision = c.revision
		if !existed {
			continue
		}
		for _, prev := range old.Credentials {
			if prev.ID == v.ID && prev.Equal(v) {
				u.Credentials[i].Revision = prev.Revision
			}
		}
	}
}

// storedRevisions checks a stored account's revisions: none while off;
// while on, AuthRevision and every credential Revision set and not after
// the account's Revision.
func (c Catalog) storedRevisions(u User) bool {
	if !c.credentialRevisions {
		return c.freshRevisions(u)
	}
	if u.AuthRevision == 0 || u.AuthRevision > u.Revision {
		return false
	}
	for _, v := range u.Credentials {
		if v.Revision == 0 || v.Revision > u.Revision {
			return false
		}
	}
	return true
}
