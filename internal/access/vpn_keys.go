// SPDX-License-Identifier: Apache-2.0

package access

import (
	"fmt"
	"slices"
	"strings"
)

// VPN access keys (0.2 VPN design, "사용자 접속키"). A VPN key is one
// Credential with Method VPNKey: the WireGuard public key of a key pair the
// user made on their own device. The cluster never makes or holds the private
// key. It is no cluster login method and opens nothing but a VPN attach (the
// virtual app decides which keys may attach).
//
//   - PublicKey is the 32-byte key, never zero, never shared with any other
//     VPN key of any account (a handshake names the key, so it must name one
//     account).
//   - Label is the user's alias; ExpiresAt (Unix seconds, 0 = none) ends it.
//     Whether it has expired is decided where it is checked.
//   - An account holds at most MaxVPNKeys; an automation account holds none.
//   - Adding or removing one moves that credential's Revision only, so no
//     session or other credential is cut. Registering and revoking are fixed
//     state (Raft); who is connected right now is live and not kept here.

// MaxVPNKeys caps an account's VPN keys.
const MaxVPNKeys = 16

// ErrVPNKeysFull: the account holds MaxVPNKeys keys.
var ErrVPNKeysFull = fmt.Errorf("%w: the account holds %d VPN keys; revoke one first", ErrInvalid, MaxVPNKeys)

// ErrVPNKeyTaken: the public key is already registered (by this or another
// account). It does not say which.
var ErrVPNKeyTaken = fmt.Errorf("%w: this VPN key is already registered", ErrConflict)

// VPNKeyChange adds one VPN key to User. Credential carries the whole public
// record: ID, Method VPNKey, PublicKey, Enabled, Label, ExpiresAt.
type VPNKeyChange struct {
	User       string
	Credential Credential
}

// VPNKeyDelete revokes one VPN key.
type VPNKeyDelete struct {
	User, Credential string
}

func countMethod(credentials []Credential, m Method) int {
	n := 0
	for _, v := range credentials {
		if v.Method == m {
			n++
		}
	}
	return n
}

// vpnKeyTaken: any account holds a VPN key with this public key.
func (c Catalog) vpnKeyTaken(key [32]byte) bool {
	for _, u := range c.users {
		for _, v := range u.Credentials {
			if v.Method == VPNKey && v.PublicKey == key {
				return true
			}
		}
	}
	return false
}

// AddVPNKey adds a VPN key at the entry's signed time at. The account itself
// or a system administrator may.
func (c Catalog) AddVPNKey(actor string, expected uint64, at int64, change VPNKeyChange) (Catalog, error) {
	if !c.credentialRevisions {
		return c, ErrInvalid
	}
	u, found := c.users[change.User]
	if !found || actor != change.User && !c.SystemAllowed(actor) || !u.Enabled {
		return c, ErrDenied
	}
	if u.Revision != expected {
		return c, ErrConflict
	}
	v := change.Credential
	if v.Method != VPNKey || !v.Enabled || v.Revision != 0 || !identifier(v.ID) || v.PublicKey == ([32]byte{}) || v.VerifierRef != "" ||
		!validCredentialLabel(v.Label) || !validCompatScope(v) || v.ExpiresAt != 0 && v.ExpiresAt <= at || u.AutomationOnly {
		return c, ErrInvalid
	}
	if slices.ContainsFunc(u.Credentials, func(o Credential) bool { return o.ID == v.ID }) {
		return c, ErrConflict
	}
	if c.vpnKeyTaken(v.PublicKey) {
		return c, ErrVPNKeyTaken
	}
	if countMethod(u.Credentials, VPNKey) >= MaxVPNKeys {
		return c, ErrVPNKeysFull
	}
	next := u
	next.Credentials = append(ownCredentials(u.Credentials), v)
	next.Revision = 0
	return c.replaceUser(expected, next)
}

// DeleteVPNKey revokes a VPN key: the account itself or a system
// administrator.
func (c Catalog) DeleteVPNKey(actor string, expected uint64, change VPNKeyDelete) (Catalog, error) {
	if !c.credentialRevisions {
		return c, ErrInvalid
	}
	u, found := c.users[change.User]
	if !found || actor != change.User && !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	if u.Revision != expected {
		return c, ErrConflict
	}
	i := slices.IndexFunc(u.Credentials, func(v Credential) bool { return v.ID == change.Credential && v.Method == VPNKey })
	if i < 0 {
		return c, ErrInvalid
	}
	next := u
	next.Credentials = slices.Delete(ownCredentials(u.Credentials), i, i+1)
	next.Revision = 0
	return c.replaceUser(expected, next)
}

// VPNKeys is the account's VPN keys, in ID order.
func (u User) VPNKeys() []Credential {
	var out []Credential
	for _, v := range ownCredentials(u.Credentials) {
		if v.Method == VPNKey {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b Credential) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// VPNKeyOwner finds the account and key that hold a public key. A key that is
// off, or whose account is off, is not found; expiry is checked by the caller.
func (c Catalog) VPNKeyOwner(key [32]byte) (User, Credential, bool) {
	for _, u := range c.users {
		if !u.Enabled {
			continue
		}
		for _, v := range u.Credentials {
			if v.Method == VPNKey && v.Enabled && v.PublicKey == key {
				return u, ownCredentials([]Credential{v})[0], true
			}
		}
	}
	return User{}, Credential{}, false
}
