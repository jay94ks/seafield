// SPDX-License-Identifier: Apache-2.0

package access

// Access token lifetimes (user account contract (1), Jay 2026-11-30): an
// access JWT (from a refresh or a federation exchange) lasts
// AccessTokenSeconds, a refresh RefreshTokenSeconds. A cluster changes them
// with set-access-policy; the new values apply to tokens issued after the
// change, and tokens already issued keep their expiry.
const (
	AccessTokenDefaultSeconds  = 3600
	AccessTokenMinSeconds      = 300
	AccessTokenMaxSeconds      = 86400
	RefreshTokenDefaultSeconds = 86400
	RefreshTokenMinSeconds     = 3600
	RefreshTokenMaxSeconds     = 2592000
)

// AccessPolicy is committed alongside users, like ClockPolicy. Revision is
// the catalog ordinal of the last explicit change; a zero lifetime is the
// default. An absent policy is both defaults.
type AccessPolicy struct {
	Revision            uint64
	AccessTokenSeconds  int64 `json:"access_token_seconds,omitempty"`
	RefreshTokenSeconds int64 `json:"refresh_token_seconds,omitempty"`
}

// AccessPolicyChange changes the named lifetimes only (the delta rule); a
// nil field keeps its value and 0 sets it back to the default.
type AccessPolicyChange struct {
	AccessTokenSeconds  *int64 `json:"access_token_seconds,omitempty"`
	RefreshTokenSeconds *int64 `json:"refresh_token_seconds,omitempty"`
}

// AccessTokenLifetime is the access JWT lifetime in seconds.
func (p AccessPolicy) AccessTokenLifetime() int64 {
	if p.AccessTokenSeconds == 0 {
		return AccessTokenDefaultSeconds
	}
	return p.AccessTokenSeconds
}

// RefreshTokenLifetime is the refresh lifetime in seconds.
func (p AccessPolicy) RefreshTokenLifetime() int64 {
	if p.RefreshTokenSeconds == 0 {
		return RefreshTokenDefaultSeconds
	}
	return p.RefreshTokenSeconds
}

// Valid reports whether both lifetimes are in range and a refresh lasts at
// least as long as the access tokens it gives. It judges the whole policy,
// so a change of one field cannot leave an invalid pair.
func (p AccessPolicy) Valid() bool {
	if p.AccessTokenSeconds != 0 && (p.AccessTokenSeconds < AccessTokenMinSeconds || p.AccessTokenSeconds > AccessTokenMaxSeconds) {
		return false
	}
	if p.RefreshTokenSeconds != 0 && (p.RefreshTokenSeconds < RefreshTokenMinSeconds || p.RefreshTokenSeconds > RefreshTokenMaxSeconds) {
		return false
	}
	return p.RefreshTokenLifetime() >= p.AccessTokenLifetime()
}

// Access is the committed policy; Revision 0 means none was ever set.
func (c Catalog) Access() AccessPolicy { return c.access }

// SetAccessPolicy applies change. Only a system administrator may, with the
// policy's own CAS (expected is the policy revision, 0 before the first
// change). The result must be Valid; a change that changes nothing is
// accepted and writes nothing.
func (c Catalog) SetAccessPolicy(actor string, expected uint64, change AccessPolicyChange) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	if change.AccessTokenSeconds == nil && change.RefreshTokenSeconds == nil {
		return c, ErrInvalid
	}
	if c.access.Revision != expected {
		return c, ErrConflict
	}
	next := c.access
	if change.AccessTokenSeconds != nil {
		next.AccessTokenSeconds = *change.AccessTokenSeconds
	}
	if change.RefreshTokenSeconds != nil {
		next.RefreshTokenSeconds = *change.RefreshTokenSeconds
	}
	if !next.Valid() {
		return c, ErrInvalid
	}
	if c.access.Revision != 0 && next == c.access {
		return c, nil
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	next.Revision = n.revision
	n.access = next
	return n, nil
}
