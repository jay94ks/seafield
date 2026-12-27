// SPDX-License-Identifier: Apache-2.0

package access

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// PublicCredential deliberately has no protected verifier reference. Field
// names and public-key encoding match the existing credential detail API.
type PublicCredential struct {
	VolumeFiles []VolumeFileGrant `json:",omitempty"`
	ID          string
	Method      Method
	PublicKey   [32]byte
	Enabled     bool
	Label       string   `json:",omitempty"`
	Operations  []string `json:",omitempty"`
	OneTime     bool     `json:",omitempty"`
	// The compat scope of a compat password (compat_credentials.go).
	Purposes  []string `json:",omitempty"`
	Tenants   []string `json:",omitempty"`
	Cluster   bool     `json:",omitempty"`
	ReadOnly  bool     `json:",omitempty"`
	ExpiresAt int64    `json:",omitempty"`
	Revision  uint64   `json:",omitempty"`
	// TokenFormat is a compat token's format; its digest is not shown.
	TokenFormat string `json:",omitempty"`
	// A pair token's refresh expiry, and why the cluster turned it off.
	RefreshExpiresAt int64  `json:",omitempty"`
	DisabledReason   string `json:",omitempty"`
	DisabledAt       int64  `json:",omitempty"`
	// Federation is a compat-federation credential's rule (public keys
	// and claim rules only).
	Federation *FederationRule `json:",omitempty"`
	// Recovery is a recovery card's public state (account-recovery-cards-v1).
	Recovery *PublicRecovery `json:",omitempty"`
}

// PublicRecovery shows a card without what recovery types: only the
// serial's first four characters (recoverycard.ShortSerial).
type PublicRecovery struct {
	SerialPrefix string
	IssuedAt     int64
	Failures     uint8
	Locked       bool
}

// Preserve the same nil/empty distinction as the stored credential without
// adding a field to historical nil or changing nonempty schema1 encoding.
func (c PublicCredential) MarshalJSON() ([]byte, error) {
	type wire PublicCredential
	if c.VolumeFiles == nil || len(c.VolumeFiles) != 0 {
		return json.Marshal(wire(c))
	}
	return json.Marshal(struct {
		wire
		VolumeFiles []VolumeFileGrant
	}{wire: wire(c), VolumeFiles: c.VolumeFiles})
}

type PublicUser struct {
	ID, Username         string
	Revision             uint64
	Enabled, SystemAdmin bool
	Credentials          []PublicCredential
	AutomationOnly       bool     `json:",omitempty"`
	Operations           []string `json:",omitempty"`
	// PrimarySeen: the account has had a key, a password or a recovery
	// card, so a first card is no longer offered (recovery_cards.go).
	PrimarySeen bool `json:",omitempty"`
}

type TenantMember struct {
	User, Username string
	Revision       uint64
	Role           Role
	Enabled        bool
	AccountEnabled bool
	Implicit       bool
	Actions        []Action
}

const catalogPageSize = 32
const catalogPageBytes = 96 << 10

// Cursor binds both independent page positions to one immutable catalog and
// one query scope. It is not authority: callers must reauthorize every page.
type catalogCursor struct {
	Revision uint64
	Scope    string
	User     string
	Node     string
}

func (c Catalog) queryCursor(scope, raw string) (catalogCursor, error) {
	value := catalogCursor{Revision: c.revision, Scope: scope}
	if raw == "" {
		return value, nil
	}
	if len(raw) > 512 {
		return value, ErrInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	var parsed catalogCursor
	if err != nil || json.Unmarshal(data, &parsed) != nil || parsed.Scope != scope ||
		(parsed.User == "" && parsed.Node == "") || parsed.User != "" && !identifier(parsed.User) || parsed.Node != "" && !identifier(parsed.Node) {
		return value, ErrInvalid
	}
	canonical, _ := json.Marshal(parsed)
	if base64.RawURLEncoding.EncodeToString(canonical) != raw {
		return value, ErrInvalid
	}
	if parsed.Revision != c.revision {
		return value, ErrConflict
	}
	return parsed, nil
}

func (p catalogCursor) encode() string {
	raw, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// PublicUserOf returns only an owned public projection, never verifier references.
func PublicUserOf(u User) PublicUser {
	row := PublicUser{ID: u.ID, Username: u.Username, Revision: u.Revision, Enabled: u.Enabled, SystemAdmin: u.SystemAdmin, AutomationOnly: u.AutomationOnly, Operations: slices.Clone(u.Operations), PrimarySeen: u.PrimarySeen}
	for _, v := range u.Credentials {
		row.Credentials = append(row.Credentials, PublicCredential{ID: v.ID, Method: v.Method, PublicKey: v.PublicKey, Enabled: v.Enabled, Label: v.Label, Operations: slices.Clone(v.Operations), OneTime: v.OneTime, VolumeFiles: ownVolumeFileGrants(v.VolumeFiles),
			Purposes: slices.Clone(v.Purposes), Tenants: slices.Clone(v.Tenants), Cluster: v.Cluster, ReadOnly: v.ReadOnly, ExpiresAt: v.ExpiresAt, Revision: compatRevision(v), TokenFormat: v.TokenFormat,
			RefreshExpiresAt: v.RefreshExpiresAt, DisabledReason: v.DisabledReason, DisabledAt: v.DisabledAt, Federation: cloneFederation(v.Federation), Recovery: publicRecovery(v.Recovery)})
	}
	slices.SortFunc(row.Credentials, func(a, b PublicCredential) int { return strings.Compare(a.ID, b.ID) })
	return row
}

// UsersPage returns owned public records, including disabled users and keys so
// administrators can manage them. Verification references never cross this API.
func (c Catalog) UsersPage(actor, after string) ([]PublicUser, string, error) {
	if !c.SystemAllowed(actor) {
		return nil, "", ErrDenied
	}
	cursor, err := c.queryCursor("users", after)
	if err != nil || cursor.Node != "" {
		if err == nil {
			err = ErrInvalid
		}
		return nil, "", err
	}
	ids := make([]string, 0, len(c.users))
	for id := range c.users {
		if id > cursor.User {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	rows := []PublicUser{}
	used := 0
	for _, id := range ids {
		row := PublicUserOf(c.users[id])
		data, _ := json.Marshal(row)
		if len(rows) >= catalogPageSize || used+len(data) > catalogPageBytes {
			if len(rows) == 0 {
				return nil, "", ErrInvalid
			}
			return rows, cursor.encode(), nil
		}
		rows, used, cursor.User = append(rows, row), used+len(data), id
	}
	return rows, "", nil
}

var tenantMemberActions = []Action{Read, CallService, ManageNetwork, Deploy, ManageSecrets, ManageVolumes, ManageRoutes, ManageServices, ManageCD, ManageRegistry, ManageTrust, ManageMembers}

// TenantMembersPage pages members and tenant-wide allowed nodes together. Large
// node allowlists must not make a single authenticated response unbounded.
func (c Catalog) TenantMembersPage(actor, tenant, after string) ([]TenantMember, []string, string, error) {
	if c.Authorize(actor, tenant, ManageMembers, "") != nil {
		return nil, nil, "", ErrDenied
	}
	cursor, err := c.queryCursor("tenant-members/"+tenant, after)
	if err != nil {
		return nil, nil, "", err
	}
	ids := []string{}
	for id, u := range c.users {
		_, explicit := c.members[memberKey(tenant, id)]
		if id > cursor.User && (explicit || u.SystemAdmin && u.Enabled) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	rows := []TenantMember{}
	for _, id := range ids[:min(len(ids), catalogPageSize)] {
		u := c.users[id]
		m, explicit := c.members[memberKey(tenant, id)]
		row := TenantMember{User: id, Username: u.Username, Revision: m.Revision, Role: m.Role, Enabled: m.Enabled, AccountEnabled: u.Enabled, Implicit: !explicit && u.SystemAdmin, Actions: []Action{}}
		if u.SystemAdmin && u.Enabled {
			row.Role, row.Enabled = Manager, true
		}
		for _, action := range tenantMemberActions {
			if c.Authorize(id, tenant, action, "") == nil {
				row.Actions = append(row.Actions, action)
			}
		}
		rows, cursor.User = append(rows, row), id
	}
	nodes := []string{}
	moreNodes := false
	for _, node := range c.tenants[tenant].AllowedNodes {
		if node <= cursor.Node {
			continue
		}
		if len(nodes) == catalogPageSize {
			moreNodes = true
			break
		}
		nodes, cursor.Node = append(nodes, node), node
	}
	next := ""
	if len(ids) > len(rows) || moreNodes {
		next = cursor.encode()
	}
	return rows, nodes, next, nil
}

// VerifierReferenced reports whether any account credential, enabled or
// not, names verifier reference ref.
func (c Catalog) VerifierReferenced(ref string) bool {
	for _, u := range c.users {
		for _, credential := range u.Credentials {
			if credential.VerifierRef == ref {
				return true
			}
		}
	}
	return false
}

// compatRevision shows a compat password's revision ("바꾼 시각" in a
// listing); other credentials keep their old public form.
func compatRevision(v Credential) uint64 {
	if !compatMethod(v.Method) && v.Method != VPNKey {
		return 0
	}
	return v.Revision
}

func publicRecovery(r *RecoveryState) *PublicRecovery {
	if r == nil {
		return nil
	}
	prefix := r.Serial
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	return &PublicRecovery{SerialPrefix: prefix, IssuedAt: r.IssuedAt, Failures: r.Failures, Locked: r.Locked}
}

// WatchUsers is every user's public record in ID order, for the change
// watch's digest. It grants no read: the watch names a row only to a login
// that may already read the users list.
func (c Catalog) WatchUsers() []PublicUser {
	ids := make([]string, 0, len(c.users))
	for id := range c.users {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]PublicUser, 0, len(ids))
	for _, id := range ids {
		out = append(out, PublicUserOf(c.users[id]))
	}
	return out
}

// WatchRevocations is every session revocation grouped by user, each group in
// session order, for the change watch's own-account digests: one pass over the
// revocations, never per user.
func (c Catalog) WatchRevocations() map[string][]Revocation {
	out := map[string][]Revocation{}
	for _, r := range c.revocations {
		out[r.User] = append(out[r.User], r)
	}
	for _, list := range out {
		slices.SortFunc(list, func(a, b Revocation) int { return strings.Compare(a.Session, b.Session) })
	}
	return out
}

// WatchMemberships is every explicit membership grouped by tenant, each group
// in user order, for the change watch's digests. One pass over the catalog,
// so a caller reading every tenant does not walk the memberships once per tenant.
func (c Catalog) WatchMemberships() map[string][]Membership {
	out := map[string][]Membership{}
	for _, m := range c.members {
		out[m.Tenant] = append(out[m.Tenant], m)
	}
	for _, list := range out {
		slices.SortFunc(list, func(a, b Membership) int { return strings.Compare(a.User, b.User) })
	}
	return out
}
