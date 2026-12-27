// SPDX-License-Identifier: Apache-2.0

package access

import "slices"

// Equal compares the public credential, including its optional action ceiling.
// Nil and empty ceilings are distinct: only nil preserves ordinary authority.
func (c Credential) Equal(other Credential) bool {
	return c.ID == other.ID && c.Method == other.Method && c.PublicKey == other.PublicKey &&
		c.VerifierRef == other.VerifierRef && c.Enabled == other.Enabled && c.Label == other.Label && c.OneTime == other.OneTime && equalVolumeFileGrants(c.VolumeFiles, other.VolumeFiles) &&
		(c.Operations == nil) == (other.Operations == nil) && slices.Equal(c.Operations, other.Operations) &&
		slices.Equal(c.Purposes, other.Purposes) && slices.Equal(c.Tenants, other.Tenants) && c.Cluster == other.Cluster && c.ReadOnly == other.ReadOnly && c.ExpiresAt == other.ExpiresAt &&
		c.TokenFormat == other.TokenFormat && c.TokenDigest == other.TokenDigest && c.PreviousDigest == other.PreviousDigest && c.RefreshExpiresAt == other.RefreshExpiresAt &&
		c.DisabledReason == other.DisabledReason && c.DisabledAt == other.DisabledAt && equalFederation(c.Federation, other.Federation) &&
		(c.Recovery == nil) == (other.Recovery == nil) && (c.Recovery == nil || *c.Recovery == *other.Recovery)
}

// A nil list preserves ordinary credentials. An explicit list is an additional
// ceiling on typed management action names, never a role or tenant grant.
func ValidCredentialOperations(operations []string) bool {
	if operations == nil {
		return true
	}
	if len(operations) == 0 || len(operations) > 64 {
		return false
	}
	seen := map[string]bool{}
	for _, operation := range operations {
		if !identifier(operation) || seen[operation] {
			return false
		}
		seen[operation] = true
	}
	return true
}

func ownCredentials(credentials []Credential) []Credential {
	out := slices.Clone(credentials)
	for i := range out {
		out[i].VolumeFiles = ownVolumeFileGrants(out[i].VolumeFiles)
		out[i].Operations = slices.Clone(out[i].Operations)
		slices.Sort(out[i].Operations)
		out[i].Purposes = slices.Clone(out[i].Purposes)
		out[i].Tenants = slices.Clone(out[i].Tenants)
		if r := out[i].Recovery; r != nil {
			copied := *r
			out[i].Recovery = &copied
		}
		out[i].Federation = cloneFederation(out[i].Federation)
	}
	return out
}

// OperationAllowed is used after normal session authentication and before every
// typed management reducer. Result lookup and settling an already accepted
// original do not turn into authorization for a new operation.
func (c Catalog) OperationAllowed(session Session, operation string) error {
	user, ok := c.users[session.User]
	if !ok || !user.Enabled || !identifier(operation) || user.Operations != nil && !slices.Contains(user.Operations, operation) {
		return ErrDenied
	}
	credential, live := c.sessionCredential(user, session.Credential, session.AccountRevision, session.CredentialRevision)
	if !live || credential.Operations != nil && !slices.Contains(credential.Operations, operation) {
		return ErrDenied
	}
	if session.Approval == nil {
		return nil
	}
	// A restricted approval key cannot widen an unrestricted
	// password/token or another credential of the same account.
	for _, approver := range user.Credentials {
		if approver.Enabled && approver.Method == PrivateKey && approver.PublicKey == session.Approval.PublicKey {
			if approver.Operations == nil || slices.Contains(approver.Operations, operation) {
				return nil
			}
			return ErrDenied
		}
	}
	return ErrDenied
}

// AccountScope is the set-account-scope payload: a change to the account's
// action ceiling and key-only flag (User.Operations, User.AutomationOnly).
// Expected is the account revision.
//
//   - Add and Remove change the ceiling's actions. Adding an action the
//     ceiling has, or removing one it lacks, is a conflict (the caller saw
//     an older account). Adding to an account with no ceiling starts one.
//   - Unlimited lifts the ceiling; it goes with no Add or Remove.
//     Removing the last action is refused: lifting is Unlimited.
//   - KeyOnly, when set, turns key-only login on or off; it must change.
type AccountScope struct {
	User        string
	Add, Remove []string `json:",omitempty"`
	Unlimited   bool     `json:",omitempty"`
	KeyOnly     *bool    `json:",omitempty"`
}

// SetAccountScope applies an AccountScope change. It goes through the same
// full-account boundary as PutUser, so a key-only account with an enabled
// password or token, or a ceiling on a system administrator, is refused, and
// every earlier session of the account ends.
func (c Catalog) SetAccountScope(actor string, expected uint64, q AccountScope) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	u, ok := c.users[q.User]
	if !ok {
		return c, ErrInvalid
	}
	if u.Revision != expected {
		return c, ErrConflict
	}
	if len(q.Add) == 0 && len(q.Remove) == 0 && !q.Unlimited && q.KeyOnly == nil || q.Unlimited && (len(q.Add) > 0 || len(q.Remove) > 0) || !ValidCredentialOperations(nilIfNone(q.Add)) || !ValidCredentialOperations(nilIfNone(q.Remove)) {
		return c, ErrInvalid
	}
	for _, op := range q.Add {
		if slices.Contains(q.Remove, op) {
			return c, ErrInvalid
		}
	}
	operations := slices.Clone(u.Operations)
	if q.Unlimited {
		if operations == nil {
			return c, ErrConflict
		}
		operations = nil
	}
	for _, op := range q.Remove {
		i := slices.Index(operations, op)
		if i < 0 {
			return c, ErrConflict
		}
		operations = slices.Delete(operations, i, i+1)
	}
	for _, op := range q.Add {
		if slices.Contains(u.Operations, op) {
			return c, ErrConflict
		}
		operations = append(operations, op)
	}
	if !q.Unlimited && len(operations) == 0 && u.Operations != nil {
		return c, ErrInvalid
	}
	if q.KeyOnly != nil {
		if *q.KeyOnly == u.AutomationOnly {
			return c, ErrConflict
		}
		u.AutomationOnly = *q.KeyOnly
	}
	u.Operations = operations
	u.Revision = 0
	return c.replaceUser(expected, u)
}

func nilIfNone(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// ExplicitOperation is OperationAllowed for an operation an unrestricted
// credential does not get: the session's own credential must list it by
// name, and an approval key cannot stand in for it. borrow-provider-key
// uses it, so only an account set up for it (the web's automation
// credential) can take a provider key out (devel/design/provider-accounts.md §4).
func (c Catalog) ExplicitOperation(session Session, operation string) error {
	if session.Approval != nil || c.OperationAllowed(session, operation) != nil {
		return ErrDenied
	}
	user := c.users[session.User]
	for _, credential := range user.Credentials {
		if credential.ID == session.Credential && credential.Enabled {
			if credential.Operations != nil && slices.Contains(credential.Operations, operation) {
				return nil
			}
			return ErrDenied
		}
	}
	return ErrDenied
}

// ProviderKeyCarrier finds the credential whose key vouches that a provider
// key lent to another session goes only to the process that holds it (the
// web's borrow key, devel/design/provider-accounts.md §4.1): an enabled
// private-key credential with public key pub that lists operation by name,
// on an enabled account whose own ceiling (if any) lists it too. It answers
// the account and credential IDs.
func (c Catalog) ProviderKeyCarrier(pub [32]byte, operation string) (user, credential string, ok bool) {
	if pub == ([32]byte{}) {
		return "", "", false
	}
	for id, u := range c.users {
		if !u.Enabled || u.Operations != nil && !slices.Contains(u.Operations, operation) {
			continue
		}
		for _, v := range u.Credentials {
			if v.Enabled && v.Method == PrivateKey && v.PublicKey == pub && v.Operations != nil && slices.Contains(v.Operations, operation) {
				return id, v.ID, true
			}
		}
	}
	return "", "", false
}

// TenantRole is the enabled role of actor in an enabled, live tenant.
func (c Catalog) TenantRole(actor, tenant string) (Role, bool) {
	m, exists := c.members[memberKey(tenant, actor)]
	t, found := c.tenants[tenant]
	if !exists || !found || !m.Enabled || !t.Enabled || t.Phase == TenantDeleted {
		return "", false
	}
	return m.Role, true
}

// ValidTenantID reports whether id has the tenant identifier form.
func ValidTenantID(id string) bool { return identifier(id) }
