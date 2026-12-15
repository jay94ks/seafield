// SPDX-License-Identifier: Apache-2.0

package access

import (
	"crypto/ed25519"
	"encoding/binary"
	"slices"
	"unicode/utf8"
)

// MinSelfPassword is the fewest code points of a password the self and
// replace paths accept.
const MinSelfPassword = 6

// ValidSelfPassword reports whether p is a UTF-8 password of at least
// MinSelfPassword code points and at most 1024 bytes.
func ValidSelfPassword(p []byte) bool {
	return len(p) <= 1024 && utf8.Valid(p) && utf8.RuneCount(p) >= MinSelfPassword
}

// SelfPasswordProofBytes is what an account's key signs to set its own
// password when it has none: the exact public input of the request, bound to
// ONE account revision and the new credential's name, plus a fresh challenge
// from the client's CSPRNG. Account CAS stops a replay after any accepted
// change; nothing reads a clock in the FSM.
func SelfPasswordProofBytes(cluster [32]byte, user string, revision uint64, credential, key string, challenge []byte) []byte {
	raw := append([]byte("sfc-self-password-1\x00"), cluster[:]...)
	raw = binary.LittleEndian.AppendUint64(raw, revision)
	for _, v := range []string{user, credential, key} {
		raw = binary.LittleEndian.AppendUint64(raw, uint64(len(v)))
		raw = append(raw, v...)
	}
	return append(raw, challenge...)
}

// HasEnabledPassword reports whether user has an enabled password.
func (c Catalog) HasEnabledPassword(user string) bool {
	u, ok := c.users[user]
	return ok && slices.ContainsFunc(u.Credentials, func(v Credential) bool { return v.Enabled && v.Method == Password })
}

// EnabledPasswords are the user's enabled passwords.
func (c Catalog) EnabledPasswords(user string) []Credential {
	u, ok := c.users[user]
	if !ok {
		return nil
	}
	var out []Credential
	for _, v := range u.Credentials {
		if v.Enabled && v.Method == Password {
			out = append(out, v)
		}
	}
	return out
}

// VerifySelfPasswordProof checks sig of an enabled private key of user.
func (c Catalog) VerifySelfPasswordProof(cluster [32]byte, user string, revision uint64, credential, key string, challenge, sig []byte) bool {
	u, ok := c.users[user]
	if !ok || !u.Enabled || len(challenge) != 32 || len(sig) != ed25519.SignatureSize {
		return false
	}
	for _, v := range u.Credentials {
		if v.ID == key && v.Enabled && v.Method == PrivateKey && ed25519.Verify(ed25519.PublicKey(v.PublicKey[:]), SelfPasswordProofBytes(cluster, user, revision, credential, key, challenge), sig) {
			return true
		}
	}
	return false
}

// SelfPasswordSession permits a password change by the account itself: a
// full login session of user made by one of its keys or passwords, never a
// recovery session and never a token's or another method's.
func (c Catalog) SelfPasswordSession(s Session, user string) bool {
	if s.User != user || IsRecoverySession(s) {
		return false
	}
	u, ok := c.users[user]
	if !ok || !u.Enabled || u.AutomationOnly {
		return false
	}
	return slices.ContainsFunc(u.Credentials, func(v Credential) bool {
		return v.ID == s.Credential && v.Enabled && (v.Method == PrivateKey || v.Method == Password)
	})
}

// ReplacePassword is a system administrator's reset: credential becomes the
// account's one enabled password in this entry; an enabled one is turned off.
func (c Catalog) ReplacePassword(actor, user string, expected uint64, credential Credential) (Catalog, error) {
	if !c.SystemAllowed(actor) || credential.Method != Password {
		return c, ErrDenied
	}
	return c.installCredential(user, expected, credential, nil, true)
}

// InstallSelfPassword is the account's own new password. With an enabled
// password the owner's fact must say it checked the current one (checked);
// without one the request must carry a valid proof of an enabled key. The
// old password is turned off in the same entry. proof is nil on the checked
// path.
func (c Catalog) InstallSelfPassword(user string, expected uint64, credential Credential, checked bool, verifyProof func() bool) (Catalog, error) {
	if credential.Method != Password {
		return c, ErrDenied
	}
	if c.HasEnabledPassword(user) {
		if !checked {
			return c, ErrDenied
		}
	} else if verifyProof == nil || !verifyProof() {
		return c, ErrDenied
	}
	return c.installCredential(user, expected, credential, nil, true)
}
