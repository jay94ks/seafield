// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"encoding/hex"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// Compat tokens (external-compat contract (2)): a bearer token tools use with the
// account's username. The web makes the token (credentials.NewCompatToken),
// shows it once and submits add-compat-token with only its digest.

const (
	// VPN access keys (the public half of a key the user made on their device).
	ActionAddVPNKey    = control.AddVPNKeyAction
	ActionDeleteVPNKey = control.DeleteVPNKeyAction

	ActionAddCompatToken = control.AddCompatTokenAction
	// External JWT exchange rules (account-compat-federation-v1).
	ActionAddCompatFederation        = control.AddCompatFederationAction
	ActionChangeCompatFederationKeys = control.ChangeCompatFederationKeysAction
	// RefusalCompatTokensFull: the account holds access.MaxCompatTokens.
	RefusalCompatTokensFull = "COMPAT_TOKENS_FULL"
)

// fakeAddCompatToken applies add-compat-token as access.AddCompatToken.
func (w *world) fakeAddCompatToken(actor string, expected, next uint64, at int64, v access.CompatTokenChange) error {
	u := w.users[v.User]
	if u == nil || actor != v.User && !w.admin(actor) || !u.rec.Enabled {
		return errForbidden
	}
	if expected != u.rec.Revision {
		return errCAS
	}
	cr := v.Credential
	d, err := hex.DecodeString(cr.TokenDigest)
	if cr.Method != access.CompatToken || !cr.Enabled || cr.Revision != 0 || cr.ID == "" || cr.TokenFormat != access.CompatTokenBearer && cr.TokenFormat != access.CompatTokenPair ||
		err != nil || len(d) != 32 || hex.EncodeToString(d) != cr.TokenDigest || len(cr.Purposes) == 0 || cr.Cluster == (len(cr.Tenants) != 0) ||
		cr.ExpiresAt != 0 && cr.ExpiresAt <= at {
		return errors.New("invalid compat token")
	}
	if cr.Cluster && !u.rec.SystemAdmin {
		return errForbidden
	}
	for _, t := range cr.Tenants {
		if _, member := w.role(v.User, t); !member {
			return errForbidden
		}
	}
	n := 0
	for _, o := range u.rec.Credentials {
		if o.ID == cr.ID || o.Method == access.CompatToken && o.TokenDigest == cr.TokenDigest {
			return errCAS
		}
		if o.Method == access.CompatToken {
			n++
		}
	}
	if n >= access.MaxCompatTokens {
		return errors.New(RefusalCompatTokensFull)
	}
	cr.Revision = next
	rec := cloneUser(u.rec)
	rec.Credentials = append(rec.Credentials, cr)
	rec.Revision = next
	u.rec = rec
	return nil
}

// CompatTokenDigest is the digest the fake holds for username's compat
// token credential (tests check that only the digest reached it).
func (f *Fake) CompatTokenDigest(username, credential string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.w.users {
		if u.rec.Username != username {
			continue
		}
		i := slices.IndexFunc(u.rec.Credentials, func(c Credential) bool { return c.ID == credential && c.Method == access.CompatToken })
		if i < 0 {
			return "", false
		}
		return u.rec.Credentials[i].TokenDigest, true
	}
	return "", false
}

// fakeAddCompatFederation applies add-compat-federation (the rule's
// shape as access.AddCompatFederation, scope as a compat token).
func (w *world) fakeAddCompatFederation(actor string, expected, next uint64, v access.CompatFederationChange) error {
	u := w.users[v.User]
	if u == nil || actor != v.User && !w.admin(actor) || !u.rec.Enabled {
		return errForbidden
	}
	if expected != u.rec.Revision {
		return errCAS
	}
	cr := v.Credential
	f := cr.Federation
	if cr.Method != access.CompatFederation || !cr.Enabled || cr.ID == "" || f == nil || f.Issuer == "" || f.Audience == "" || len(f.Keys) == 0 ||
		!slices.ContainsFunc(f.Claims, func(c access.FederationClaim) bool { return c.Name == "sub" }) || len(cr.Purposes) == 0 || cr.Cluster == (len(cr.Tenants) != 0) {
		return errors.New("invalid compat federation")
	}
	if cr.Cluster && !u.rec.SystemAdmin {
		return errForbidden
	}
	for _, t := range cr.Tenants {
		if _, member := w.role(v.User, t); !member {
			return errForbidden
		}
	}
	if slices.ContainsFunc(u.rec.Credentials, func(o Credential) bool { return o.ID == cr.ID }) {
		return errCAS
	}
	cr.Revision = next
	rec := cloneUser(u.rec)
	rec.Credentials = append(rec.Credentials, cr)
	rec.Revision = next
	u.rec = rec
	return nil
}

// fakeChangeCompatFederationKeys applies a key delta at the rule's
// revision; one key always stays.
func (w *world) fakeChangeCompatFederationKeys(actor string, expected, next uint64, v access.CompatFederationKeys) error {
	u := w.users[v.User]
	if u == nil || actor != v.User && !w.admin(actor) {
		return errForbidden
	}
	rec := cloneUser(u.rec)
	i := slices.IndexFunc(rec.Credentials, func(c Credential) bool { return c.ID == v.Credential && c.Method == access.CompatFederation })
	if i < 0 {
		return errors.New("unknown federation rule")
	}
	cr := rec.Credentials[i]
	if cr.Revision != expected {
		return errCAS
	}
	f := *cr.Federation
	keys := slices.Clone(f.Keys)
	for _, kid := range v.Remove {
		j := slices.IndexFunc(keys, func(k access.FederationKey) bool { return k.Kid == kid })
		if j < 0 {
			return errors.New("unknown kid")
		}
		keys = slices.Delete(keys, j, j+1)
	}
	for _, k := range v.Add {
		if slices.ContainsFunc(keys, func(o access.FederationKey) bool { return o.Kid == k.Kid }) {
			return errors.New("kid taken")
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return errors.New("one key stays")
	}
	f.Keys, cr.Federation, cr.Revision = keys, &f, next
	rec.Credentials[i] = cr
	rec.Revision = next
	u.rec = rec
	return nil
}
