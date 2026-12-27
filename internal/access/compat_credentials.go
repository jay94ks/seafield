// SPDX-License-Identifier: Apache-2.0

package access

import "slices"

// External-compat passwords (external-compat contract (2); X10
// account-compat-credentials-v1). A compat password is one Credential of a
// cluster account with Method CompatPassword: the compat ID is the account's
// username, the password is set by the account itself, and its verifier
// lives in the builtin vault like the account password (VerifierRef). It
// never logs in to the cluster.
//
//   - Purposes: the access points it opens. Two compat passwords of one
//     account never share a purpose ("*" shares every one), so an access
//     point finds at most one by username and purpose. At most
//     MaxCompatPasswords per account.
//   - Scope: Tenants (sorted, never empty) or Cluster, fixed when it is set
//     and checked against the account's current memberships and roles on
//     every use. A membership that goes away keeps the record and refuses
//     that tenant; a retired tenant leaves every scope in the same entry
//     (FinishTenantRetirement), and one left with no tenant is deleted.
//   - ExpiresAt: 0 is never. The catalog only refuses one already past at
//     its own entry's signed time; whether it has expired is decided where it
//     is checked (credential-check), with the cluster clock skew.
//   - Every change moves that credential's Revision only (credential
//     revisions are required), so no session or other credential is cut.

// CompatPurposes are the access points a compat password may open; "*" is
// every one, including ones added later.
var CompatPurposes = []string{"registry", "s3", "sftp"}

const (
	CompatAllPurposes = "*"
	// MaxCompatPasswords caps an account's compat passwords. Purposes
	// cannot overlap, so with today's three purposes it is never reached;
	// it holds once more purposes are added.
	MaxCompatPasswords = 4
	maxCompatTenants   = 64
)

// CompatPasswordChange sets (adds, or replaces under the same ID) one compat
// password of the acting account. Credential carries the public record; its
// VerifierRef is the vault record the write path stored.
type CompatPasswordChange struct {
	User       string
	Credential Credential
}

// CompatCredentialDelete removes one compat credential. With Tenant set it
// removes only that tenant from its scope (a tenant manager's revocation)
// and deletes the credential when no tenant is left.
type CompatCredentialDelete struct {
	User, Credential string
	Tenant           string `json:",omitempty"`
}

func validPurposes(p []string) bool {
	if len(p) == 0 || len(p) > len(CompatPurposes) {
		return false
	}
	if slices.Contains(p, CompatAllPurposes) {
		return len(p) == 1
	}
	for i, v := range p {
		if !slices.Contains(CompatPurposes, v) || i > 0 && p[i-1] >= v {
			return false
		}
	}
	return true
}

func purposesOverlap(a, b []string) bool {
	if slices.Contains(a, CompatAllPurposes) || slices.Contains(b, CompatAllPurposes) {
		return true
	}
	return slices.ContainsFunc(a, func(v string) bool { return slices.Contains(b, v) })
}

// validCompatScope: compat fields only on a compat password or token, and
// on one a purpose list and exactly one scope.
func validCompatScope(v Credential) bool {
	if v.Method == VPNKey {
		// A VPN key has no purpose or tenant scope; it may expire.
		return v.Purposes == nil && v.Tenants == nil && !v.Cluster && !v.ReadOnly && v.ExpiresAt >= 0 &&
			!v.OneTime && v.Operations == nil && v.VolumeFiles == nil
	}
	if !compatMethod(v.Method) {
		return v.Purposes == nil && v.Tenants == nil && !v.Cluster && !v.ReadOnly && v.ExpiresAt == 0
	}
	if !validPurposes(v.Purposes) || v.Cluster == (len(v.Tenants) != 0) || len(v.Tenants) > maxCompatTenants || v.ExpiresAt < 0 ||
		v.OneTime || v.Operations != nil || v.VolumeFiles != nil || !slices.IsSorted(v.Tenants) {
		return false
	}
	for i, t := range v.Tenants {
		if !identifier(t) || i > 0 && v.Tenants[i-1] == t {
			return false
		}
	}
	return true
}

// validCompatCredentials checks every credential's compat fields and an
// account's compat passwords together: at most MaxCompatPasswords, no shared
// purpose.
func validCompatCredentials(credentials []Credential) bool {
	var compat []Credential
	tokens := 0
	for _, v := range credentials {
		if !validCompatScope(v) {
			return false
		}
		if v.Method == CompatToken {
			tokens++
		}
		if v.Method != CompatPassword {
			continue
		}
		for _, o := range compat {
			if purposesOverlap(o.Purposes, v.Purposes) {
				return false
			}
		}
		compat = append(compat, v)
	}
	return len(compat) <= MaxCompatPasswords && tokens <= MaxCompatTokens && countMethod(credentials, VPNKey) <= MaxVPNKeys
}

// CompatPassword finds the account's compat password that opens purpose.
func (u User) CompatPassword(purpose string) (Credential, bool) {
	for _, v := range u.Credentials {
		if v.Method == CompatPassword && (slices.Contains(v.Purposes, purpose) || slices.Contains(v.Purposes, CompatAllPurposes)) {
			return v, true
		}
	}
	return Credential{}, false
}

// SetCompatPassword is the account setting its own compat password. Only the
// account itself sets one (an administrator revokes, never sets); at is the
// entry's signed time. A tenant scope names tenants the account is an
// enabled member of; the cluster scope needs a system administrator. An
// existing compat password with the same ID is replaced (a new password or
// scope); any other one sharing a purpose is a conflict.
func (c Catalog) SetCompatPassword(actor string, expected uint64, at int64, change CompatPasswordChange) (Catalog, error) {
	if !c.credentialRevisions {
		return c, ErrInvalid
	}
	u, found := c.users[change.User]
	if !found || actor != change.User || !u.Enabled || u.AutomationOnly {
		return c, ErrDenied
	}
	if u.Revision != expected {
		return c, ErrConflict
	}
	v := change.Credential
	if v.Method != CompatPassword || !v.Enabled || v.Revision != 0 || !identifier(v.ID) || !validCompatScope(v) || v.ExpiresAt != 0 && v.ExpiresAt <= at ||
		v.PublicKey != ([32]byte{}) || !validCredentialLabel(v.Label) {
		return c, ErrInvalid
	}
	if v.Cluster && !u.SystemAdmin {
		return c, ErrDenied
	}
	for _, tenant := range v.Tenants {
		m, member := c.members[memberKey(tenant, u.ID)]
		t, known := c.tenants[tenant]
		if !member || !m.Enabled || !known || !t.Enabled || t.Phase != TenantActive {
			return c, ErrDenied
		}
	}
	next := u
	next.Credentials = ownCredentials(u.Credentials)
	replaced := false
	for i, o := range next.Credentials {
		if o.ID != v.ID {
			continue
		}
		if o.Method != CompatPassword {
			return c, ErrConflict
		}
		next.Credentials[i], replaced = v, true
	}
	if !replaced {
		next.Credentials = append(next.Credentials, v)
	}
	for _, o := range next.Credentials {
		if o.ID != v.ID && o.Method == CompatPassword && purposesOverlap(o.Purposes, v.Purposes) {
			return c, ErrConflict
		}
	}
	next.Revision = 0
	return c.replaceUser(expected, next)
}

// DeleteCompatCredential revokes a compat credential: the account itself or
// a system administrator deletes it; a manager of a tenant in its scope
// removes that tenant (Tenant), deleting it when none is left.
func (c Catalog) DeleteCompatCredential(actor string, expected uint64, change CompatCredentialDelete) (Catalog, error) {
	if !c.credentialRevisions {
		return c, ErrInvalid
	}
	u, found := c.users[change.User]
	if !found {
		return c, ErrDenied
	}
	if u.Revision != expected {
		return c, ErrConflict
	}
	i := slices.IndexFunc(u.Credentials, func(v Credential) bool { return v.ID == change.Credential })
	if i < 0 || !compatMethod(u.Credentials[i].Method) {
		return c, ErrInvalid
	}
	whole := actor == change.User || c.SystemAllowed(actor)
	if change.Tenant != "" && !slices.Contains(u.Credentials[i].Tenants, change.Tenant) {
		return c, ErrInvalid
	}
	if !whole && (change.Tenant == "" || !c.manager(actor, change.Tenant)) {
		return c, ErrDenied
	}
	next := u
	next.Credentials = ownCredentials(u.Credentials)
	if change.Tenant != "" {
		next.Credentials[i].Tenants = slices.DeleteFunc(next.Credentials[i].Tenants, func(t string) bool { return t == change.Tenant })
	}
	if change.Tenant == "" || len(next.Credentials[i].Tenants) == 0 {
		next.Credentials = slices.Delete(next.Credentials, i, i+1)
	}
	next.Revision = 0
	return c.replaceUser(expected, next)
}

// leaveCompatScopes removes a retired tenant from every compat scope inside
// FinishTenantRetirement's entry (n is that entry's candidate). It touches
// only accounts holding such a scope, so with none the result is the same
// as before compat passwords.
func (n Catalog) leaveCompatScopes(tenant string) {
	for id, u := range n.users {
		changed := false
		kept := u.Credentials[:0:0]
		for _, v := range u.Credentials {
			if compatMethod(v.Method) && slices.Contains(v.Tenants, tenant) {
				changed = true
				v.Tenants = slices.DeleteFunc(slices.Clone(v.Tenants), func(t string) bool { return t == tenant })
				if len(v.Tenants) == 0 {
					continue
				}
				v.Revision = n.revision
			}
			kept = append(kept, v)
		}
		if !changed {
			continue
		}
		u.Credentials = kept
		u.Revision = n.revision
		n.users[id] = u
	}
}

// CompatCredential is the account's compat password or token with this
// ID at this revision, as it is now: the account and the credential turned
// on, the purpose open, and not past its expiry plus the cluster clock skew.
// A token issued from it is refused as soon as any of that changes.
func (c Catalog) CompatCredential(user, credential string, revision uint64, purpose string, now int64) (User, Credential, error) {
	u, ok := c.users[user]
	if !ok || !u.Enabled {
		return User{}, Credential{}, ErrDenied
	}
	for _, v := range u.Credentials {
		if v.ID != credential || !compatMethod(v.Method) || v.Revision != revision {
			continue
		}
		if !v.Enabled || v.ExpiresAt != 0 && now >= v.ExpiresAt+c.ClockSkew() || !slices.Contains(v.Purposes, purpose) && !slices.Contains(v.Purposes, CompatAllPurposes) {
			return User{}, Credential{}, ErrDenied
		}
		owned, _ := c.User(user)
		return owned, ownCredentials([]Credential{v})[0], nil
	}
	return User{}, Credential{}, ErrDenied
}

// AccountOperationAllowed: the account's own action ceiling (a compat
// password has no session to carry one).
func (u User) AccountOperationAllowed(operation string) bool {
	return u.Operations == nil || slices.Contains(u.Operations, operation)
}
