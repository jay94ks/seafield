// SPDX-License-Identifier: Apache-2.0

package access

import "slices"

// InstallInitialCredential is the deterministic publication boundary. Provider
// authentication and write evidence belong to the control/adapter boundary.
// It never replaces an existing method: a new password or token needs every
// earlier one of its kind turned off (a new invitation after a used one).
// card is the account's first recovery card when credential is its first
// password (nil otherwise): the administrator who sets the password gets
// the card too, and hands both over.
func (c Catalog) InstallInitialCredential(actor, user string, expected uint64, credential Credential, card *Credential) (Catalog, error) {
	if !c.SystemAllowed(actor) || card != nil && credential.Method != Password {
		return c, ErrDenied
	}
	return c.installCredential(user, expected, credential, card, false)
}

// InstallRecoveredPassword is a recovery session's new password for its
// own account (the control boundary checked the session is one). It
// replaces the lost password in the same entry: an enabled one is turned
// off, so the account still has one enabled password.
func (c Catalog) InstallRecoveredPassword(user string, expected uint64, credential Credential) (Catalog, error) {
	if !c.recoveryCards || credential.Method != Password {
		return c, ErrDenied
	}
	u, ok := c.User(user)
	if !ok || u.Revision != expected {
		return c, ErrConflict
	}
	return c.installCredential(user, expected, credential, nil, true)
}

// DisableRecoveredCredential is a recovery session turning off a lost
// login method of its own account: a key, a password or a token, never the
// card. At least one other enabled key or password stays.
func (c Catalog) DisableRecoveredCredential(user string, expected uint64, change CredentialDisable) (Catalog, error) {
	if !c.recoveryCards || change.User != user {
		return c, ErrDenied
	}
	u, ok := c.User(user)
	if !ok || !u.Enabled {
		return c, ErrDenied
	}
	if u.Revision != expected {
		return c, ErrConflict
	}
	u.Credentials = ownCredentials(u.Credentials)
	found := false
	for i, v := range u.Credentials {
		if v.ID == change.Credential {
			if !v.Enabled || v.Method == RecoveryCard {
				return c, ErrInvalid
			}
			u.Credentials[i].Enabled, found = false, true
		}
	}
	if !found || !slices.ContainsFunc(u.Credentials, func(v Credential) bool {
		return v.Enabled && (v.Method == PrivateKey || v.Method == Password)
	}) {
		return c, ErrInvalid
	}
	u.Revision = 0
	return c.replaceUser(expected, u)
}

// replace turns an enabled credential of the same method off first.
func (c Catalog) installCredential(user string, expected uint64, credential Credential, card *Credential, replace bool) (Catalog, error) {
	u, ok := c.User(user)
	if !ok || u.Revision != expected {
		return c, ErrConflict
	}
	if replace {
		u.Credentials = ownCredentials(u.Credentials)
		for i := range u.Credentials {
			if u.Credentials[i].Method == credential.Method {
				u.Credentials[i].Enabled = false
			}
		}
	}
	if !u.Enabled || u.AutomationOnly || credential.Method != Password && credential.Method != Token || !credential.Enabled || credential.Operations != nil || credential.OneTime != (credential.Method == Token) {
		return c, ErrInvalid
	}
	for _, old := range u.Credentials {
		if old.Enabled && old.Method == credential.Method || old.ID == credential.ID {
			return c, ErrConflict
		}
	}
	old := u
	u.Credentials = append(ownCredentials(u.Credentials), credential)
	u, err := c.withFirstCard(old, u, card)
	if err != nil {
		return c, err
	}
	u.Revision = 0
	return c.replaceUser(expected, u)
}
