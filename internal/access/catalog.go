// SPDX-License-Identifier: Apache-2.0

// Package access is the deterministic user/tenant policy core. Authentication,
// clocks, credential verification and durable publication belong to adapters.
package access

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/nodeid"
)

var (
	ErrInvalid  = errors.New("invalid account or tenant policy")
	ErrDenied   = errors.New("access denied")
	ErrConflict = errors.New("policy revision conflict")

	// The refusals of a login whose proof held (user account contract (1),
	// "거절 코드"). Each is ErrDenied too; before the proof every refusal is
	// plain ErrDenied, so a refusal never tells whether an account exists.
	ErrUserDisabled        = fmt.Errorf("%w: the account is turned off", ErrDenied)
	ErrCredentialSuspended = fmt.Errorf("%w: the credential is turned off", ErrDenied)
	ErrCredentialExpired   = fmt.Errorf("%w: the credential has expired", ErrDenied)
)

type Method string

const (
	Password   Method = "password"
	PrivateKey Method = "private-key"
	Token      Method = "token"
	// CompatPassword is an external-compat password (external-compat
	// contract (2)): the cluster username and a password of its own for
	// tools that cannot log in to the cluster (docker login). It never logs
	// in to the cluster or renews a session (compat_credentials.go).
	CompatPassword Method = "compat-password"
	// CompatToken is an external-compat token (compat_tokens.go): a secret
	// the requesting client generated, kept here only as its SHA-256.
	CompatToken Method = "compat-token"
	// RecoveryCard is an account's recovery card. It never logs in: only
	// the recovery entrance accepts it, and it opens a recovery session.
	RecoveryCard Method = "recovery-card"
	// VPNKey is a WireGuard access key of a cluster account (vpn_keys.go):
	// the public key of a key pair the user made on their own device. It
	// never logs in to the cluster.
	VPNKey Method = "wireguard-key"
)

// Credential contains only public metadata and protected-backend references.
// Password/token verification material must never be placed in this record.
type Credential struct {
	ID          string
	Method      Method
	PublicKey   [32]byte
	VerifierRef string
	Enabled     bool
	Label       string            `json:",omitempty"`
	Operations  []string          `json:",omitempty"`
	OneTime     bool              `json:",omitempty"`
	VolumeFiles []VolumeFileGrant `json:",omitempty"`
	// Revision is the catalog revision of this credential's last change
	// (credential-revisions on; 0 before). It moves with this credential
	// only, so changing one credential never cuts another's sessions.
	Revision uint64 `json:",omitempty"`
	// The external-compat scope (compat-password only, compat_credentials.go).
	// Purposes are the access points it opens ("registry", "s3", "sftp" or
	// "*" for every one, later ones too). It covers either Tenants or the
	// cluster (Cluster), never both. ReadOnly allows reading only (registry:
	// pull). ExpiresAt (Unix seconds, 0 = never) ends it.
	Purposes  []string `json:",omitempty"`
	Tenants   []string `json:",omitempty"`
	Cluster   bool     `json:",omitempty"`
	ReadOnly  bool     `json:",omitempty"`
	ExpiresAt int64    `json:",omitempty"`
	// TokenFormat and TokenDigest describe a compat token (Method
	// CompatToken only): its format ("bearer") and the lowercase hex
	// SHA-256 of its secret.
	TokenFormat string `json:",omitempty"`
	TokenDigest string `json:",omitempty"`
	// A pair token's refresh (TokenFormat "pair", compat_pair.go): the
	// digest it was rotated from (one kept, to tell a retry from a reuse)
	// and when the current refresh ends.
	PreviousDigest   string `json:",omitempty"`
	RefreshExpiresAt int64  `json:",omitempty"`
	// DisabledReason and DisabledAt say why the cluster itself turned a
	// compat token off (CompatRefreshReused) and when (the reporting
	// node's time); only on a turned-off compat token.
	DisabledReason string `json:",omitempty"`
	DisabledAt     int64  `json:",omitempty"`
	// Federation is a compat-federation credential's trust rule
	// (compat_federation.go; nil for every other credential).
	Federation *FederationRule `json:",omitempty"`
	// Recovery is the state of a recovery card (Method RecoveryCard only,
	// account-recovery-cards-v1; nil for every other credential).
	Recovery *RecoveryState `json:",omitempty"`
}

// Nil keeps the original schema1 bytes. An explicit empty ceiling means deny
// all, so only that case must override omitempty through every JSON boundary.
func (c Credential) MarshalJSON() ([]byte, error) {
	type wire Credential
	if c.VolumeFiles == nil || len(c.VolumeFiles) != 0 {
		return json.Marshal(wire(c))
	}
	return json.Marshal(struct {
		wire
		VolumeFiles []VolumeFileGrant
	}{wire: wire(c), VolumeFiles: c.VolumeFiles})
}

type User struct {
	ID, Username         string
	Revision             uint64
	Enabled, SystemAdmin bool
	Credentials          []Credential
	AutomationOnly       bool `json:",omitempty"`
	// Operations: the account's action ceiling (set-account-scope), on top
	// of every credential's own ceiling. Nil = no account ceiling. A system
	// administrator has none, so the installation keeps a usable admin.
	Operations []string `json:",omitempty"`
	// AuthRevision is the catalog revision of the account's last change
	// that touches every session: Username, Enabled, SystemAdmin,
	// Operations or AutomationOnly (credential-revisions on; 0 before).
	// Sessions carry it as AccountRevision. Revision still moves with
	// every change and stays the CAS value.
	AuthRevision uint64 `json:",omitempty"`
	// RecoveryRequest is a root-majority card request in progress
	// (account-recovery-cards-v1; recovery_cards.go).
	RecoveryRequest *RecoveryRequest `json:",omitempty"`
	// PrimarySeen: the account has had a private key or a password, or a
	// recovery card (account-recovery-cards-v1). The FSM sets it and never
	// clears it; a first card comes only while it is off.
	PrimarySeen bool `json:",omitempty"`
	// Adopted says the account was registered from an export of an older
	// cluster (adopt-user) rather than created here.
	Adopted *Adopted `json:",omitempty"`
}
type Role string

const (
	Manager Role = "manager"
	Viewer  Role = "viewer"
)

type Membership struct {
	Tenant, User string
	Role         Role
	Revision     uint64
	Enabled      bool
}
type Tenant struct {
	ID           string
	Revision     uint64
	Enabled      bool
	Phase        TenantPhase
	Retirement   *TenantRetirement
	AllowedNodes []string
	ImageSources []TrustRule
	// Adopted says the tenant was registered from an export of an older
	// cluster (adopt-tenant) rather than created.
	Adopted *Adopted `json:",omitempty"`
}

// Adopted is where an adopted record came from: the export item's digest, its
// old ID and its revision there. It is the record's provenance; the same
// ExportDigest again is the same adoption.
type Adopted struct {
	ExportDigest string
	OldID        string
	OldRevision  uint64
	// Left and Members belong to an account: its own revision, and the number
	// of its memberships, as the adoption or the last replacement left them
	// (the memberships carry the same revision). An account or a membership
	// that is not as left was changed in this cluster. A tenant records only
	// Left, the same way.
	Left    uint64 `json:",omitempty"`
	Members int    `json:",omitempty"`
}
type Action string

const (
	Read           Action = "read"
	CallService    Action = "call-service"
	ManageNetwork  Action = "network"
	Deploy         Action = "deploy"
	ManageSecrets  Action = "secrets"
	ManageVolumes  Action = "volumes"
	ManageRoutes   Action = "routes"
	ManageServices Action = "network-services"
	ManageCD       Action = "cd"
	ManageRegistry Action = "registry"
	ManageTrust    Action = "image-trust"
	ManageMembers  Action = "members"
)

const maxRecords = 4096

// Catalog is immutable. Every transition returns an owned candidate which the
// caller must persist atomically with its request result before publication.
type Catalog struct {
	volumeFiles []VolumeFileFolderGrant
	revision    uint64
	anchor      [32]byte
	users       map[string]User
	tenants     map[string]Tenant
	members     map[string]Membership
	revocations map[string]Revocation
	nodeCLI     NodeCLIPolicy
	clock       ClockPolicy
	access      AccessPolicy
	// adoptedSettings remembers the export items cluster settings came from.
	adoptedSettings []AdoptedSetting
	vps             VPSPolicy
	nodeKeys        map[[32]byte]bool // borrowed membership context, never checkpointed
	// credentialRevisions: per-credential revisions are on (X10
	// account-credential-revisions-v1, credential_revisions.go).
	credentialRevisions bool
	// recoveryCards: recovery cards are on (X10 account-recovery-cards-v1,
	// recovery_cards.go). Needs credentialRevisions.
	recoveryCards bool
	// trustPrefixes: ChangeTrust may add a path prefix rule (0.1.0
	// baseline: set on every catalog entry). Never stored.
	trustPrefixes bool
	// compatTokens: a new account never brings a compat password either
	// (0.1.0 baseline: set on every catalog entry). Never stored.
	compatTokens bool
	// compatPairs: a pair token may be added (0.1.0 baseline: set on every
	// catalog entry). Never stored.
	compatPairs bool
	// compatFederation (0.1.0 baseline: set on every catalog entry): the
	// entry may add or change a compat-federation credential.
	compatFederation bool
	// deleted: tombstones of deleted accounts, ID → deleting revision
	// (delete_user.go).
	deleted map[string]uint64
}

func New(anchor [32]byte) (Catalog, error) {
	if anchor == ([32]byte{}) {
		return Catalog{}, ErrInvalid
	}
	return Catalog{anchor: anchor, users: map[string]User{}, tenants: map[string]Tenant{}, members: map[string]Membership{}, revocations: map[string]Revocation{}}, nil
}
func (c Catalog) Revision() uint64             { return c.revision }
func (c Catalog) AwaitingAdmin() bool          { return c.anchor != ([32]byte{}) }
func (c Catalog) Counts() (users, tenants int) { return len(c.users), len(c.tenants) }
func (c Catalog) User(id string) (User, bool) {
	u, ok := c.users[id]
	u.Credentials = ownCredentials(u.Credentials)
	return u, ok
}

// Username resolves the exact canonical login name to an owned public record.
// It does not authenticate a credential or grant any node/member permission.
func (c Catalog) Username(name string) (User, bool) {
	if !username(name) {
		return User{}, false
	}
	for _, u := range c.users {
		if u.Username == name {
			return c.User(u.ID)
		}
	}
	return User{}, false
}
func (c Catalog) Tenant(id string) (Tenant, bool) { t, ok := c.tenants[id]; return ownTenant(t), ok }

// Tenants is the complete owned FSM view. External callers must apply their
// own current authorization; VisibleTenants remains the user listing boundary.
func (c Catalog) Tenants() []Tenant {
	var out []Tenant
	for _, tenant := range c.tenants {
		out = append(out, ownTenant(tenant))
	}
	slices.SortFunc(out, func(a, b Tenant) int { return strings.Compare(a.ID, b.ID) })
	return out
}
func ownTenant(t Tenant) Tenant {
	t.AllowedNodes = slices.Clone(t.AllowedNodes)
	t.ImageSources = slices.Clone(t.ImageSources)
	if t.Retirement != nil {
		r := ownRetirement(*t.Retirement)
		t.Retirement = &r
	}
	return t
}
func memberKey(tenant, user string) string { return tenant + "/" + user }
func (c Catalog) Membership(tenant, user string) (Membership, bool) {
	m, ok := c.members[memberKey(tenant, user)]
	return m, ok
}

// Memberships returns every tenant membership, sorted by tenant then user.
func (c Catalog) Memberships() []Membership {
	out := make([]Membership, 0, len(c.members))
	for _, m := range c.members {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Membership) int {
		if d := strings.Compare(a.Tenant, b.Tenant); d != 0 {
			return d
		}
		return strings.Compare(a.User, b.User)
	})
	return out
}

func identifier(s string) bool {
	// A server id (devel/design/node-internal-id.md) is a valid id too.
	if nodeid.Text(s) {
		return true
	}
	if len(s) < 1 || len(s) > 63 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
			return false
		}
	}
	return true
}
func username(s string) bool {
	if len(s) < 1 || len(s) > 63 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, b := range []byte(s) {
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-' || b == '.' || b == '_') {
			return false
		}
	}
	return true
}
func validUser(u User) bool {
	if !identifier(u.ID) || !username(u.Username) || len(u.Credentials) > 64 || !ValidCredentialOperations(u.Operations) || u.SystemAdmin && u.Operations != nil {
		return false
	}
	// An ordinary account can await its first credential. It cannot log in,
	// and cannot serve as the installation's usable administrator.
	if len(u.Credentials) == 0 {
		return !u.SystemAdmin && u.RecoveryRequest == nil
	}
	seen, keys, vpnKeys, enabled, cards := map[string]bool{}, map[[32]byte]bool{}, map[[32]byte]bool{}, 0, 0
	if !validCompatCredentials(u.Credentials) {
		return false
	}
	for _, v := range u.Credentials {
		if !identifier(v.ID) || seen[v.ID] || !validCredentialLabel(v.Label) || !ValidCredentialOperations(v.Operations) || !validVolumeFileGrants(v.VolumeFiles) || !validVolumeFileCredential(v) || v.OneTime && v.Method != Token || u.AutomationOnly && v.Enabled && v.Method != PrivateKey && v.Method != CompatToken {
			return false
		}
		seen[v.ID] = true
		switch v.Method {
		case PrivateKey:
			if v.PublicKey == ([32]byte{}) || keys[v.PublicKey] || v.VerifierRef != "" {
				return false
			}
			keys[v.PublicKey] = true
		case VPNKey:
			if v.PublicKey == ([32]byte{}) || vpnKeys[v.PublicKey] || v.VerifierRef != "" || u.AutomationOnly {
				return false
			}
			vpnKeys[v.PublicKey] = true
		case CompatToken:
			if v.PublicKey != ([32]byte{}) || v.VerifierRef != "" || !validTokenFields(v) {
				return false
			}
		case CompatFederation:
			if v.PublicKey != ([32]byte{}) || v.VerifierRef != "" || !validFederationRule(v.Federation) {
				return false
			}
		case Password, Token, CompatPassword:
			if v.PublicKey != ([32]byte{}) || len(v.VerifierRef) < 1 || len(v.VerifierRef) > 256 || strings.ContainsAny(v.VerifierRef, "\x00\r\n") {
				return false
			}
		case RecoveryCard:
			// One card per account, never on an automation account; it is
			// not a login method, so it does not count below.
			if cards++; cards > 1 || u.AutomationOnly || !validRecoveryCredential(v) {
				return false
			}
			continue
		default:
			return false
		}
		if v.Recovery != nil || v.Method != CompatFederation && v.Federation != nil || v.Method != CompatToken && (v.TokenFormat != "" || v.TokenDigest != "" || v.PreviousDigest != "" || v.RefreshExpiresAt != 0) || !validDisabledReason(v) {
			return false
		}
		// A compat password or token is no cluster login method.
		if v.Enabled && !compatMethod(v.Method) && v.Method != VPNKey {
			enabled++
		}
	}
	// A card is a way back to the account's other credentials, never the
	// only thing an account holds.
	if cards == len(u.Credentials) || !validRecoveryRequest(u.RecoveryRequest) || u.RecoveryRequest != nil && u.AutomationOnly {
		return false
	}
	// Likewise an ordinary account whose every method is off (a revoked
	// invitation): only an administrator can give it a new one.
	if enabled == 0 && u.SystemAdmin {
		return false
	}
	raw, err := json.Marshal(PublicUserOf(u))
	return err == nil && len(raw) <= 96<<10
}
func (c Catalog) clone() (Catalog, error) {
	if c.users == nil || c.tenants == nil || c.members == nil || c.revocations == nil || c.revision == ^uint64(0) {
		return c, ErrInvalid
	}
	n := Catalog{revision: c.revision + 1, anchor: c.anchor, users: map[string]User{}, tenants: map[string]Tenant{}, members: map[string]Membership{}, revocations: map[string]Revocation{}}
	n.volumeFiles = slices.Clone(c.volumeFiles)
	n.nodeCLI = c.nodeCLI
	n.clock = c.clock
	n.access = c.access
	n.adoptedSettings = slices.Clone(c.adoptedSettings)
	n.vps = c.vps
	n.credentialRevisions = c.credentialRevisions
	n.recoveryCards = c.recoveryCards
	n.trustPrefixes = c.trustPrefixes
	n.compatTokens = c.compatTokens
	n.compatPairs = c.compatPairs
	n.compatFederation = c.compatFederation
	n.deleted = make(map[string]uint64, len(c.deleted)+1)
	for k, v := range c.deleted {
		n.deleted[k] = v
	}
	// WithNodeKeys owns this immutable context; no transition mutates its map.
	n.nodeKeys = c.nodeKeys
	for k, v := range c.users {
		v.Credentials = ownCredentials(v.Credentials)
		v.Operations = slices.Clone(v.Operations)
		n.users[k] = v
	}
	for k, v := range c.tenants {
		n.tenants[k] = ownTenant(v)
	}
	for k, v := range c.members {
		n.members[k] = v
	}
	for k, v := range c.revocations {
		n.revocations[k] = v
	}
	return n, nil
}

// Enroll consumes the installation's administrator-enrollment anchor. It never
// creates a tenant, image policy or operating resource as a side effect.
func (c Catalog) Enroll(provenKey [32]byte, u User) (Catalog, error) {
	if !c.AwaitingAdmin() || provenKey != c.anchor {
		return c, ErrDenied
	}
	if len(c.users) != 0 || !validUser(u) || !u.Enabled || !u.SystemAdmin || u.Revision != 0 || c.bringsCompat(u) {
		return c, ErrInvalid
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	if !n.freshRevisions(u) {
		return c, ErrInvalid
	}
	u.Revision = n.revision
	u.Credentials = ownCredentials(u.Credentials)
	u.Operations = slices.Clone(u.Operations)
	slices.Sort(u.Operations)
	n.stampRevisions(User{}, false, &u)
	n.users[u.ID] = u
	n.anchor = [32]byte{}
	return n, nil
}
func (c Catalog) SystemAllowed(actor string) bool {
	u, ok := c.users[actor]
	return ok && u.Enabled && u.SystemAdmin
}
func (c Catalog) Authorize(actor, tenant string, action Action, node string) error {
	return c.authorize(actor, tenant, action, node, false)
}

// AuthorizeCleanup only authorizes settlement of original resources/operations.
// Consumers must not use it for new creates, dispatches or permission grants.
// An old node grant is unnecessary for removing an already owned resource.
func (c Catalog) AuthorizeCleanup(actor, tenant string, action Action) error {
	return c.authorize(actor, tenant, action, "", true)
}
func (c Catalog) authorize(actor, tenant string, action Action, node string, cleanup bool) error {
	u, ok := c.users[actor]
	if !ok || !u.Enabled {
		return ErrDenied
	}
	t, ok := c.tenants[tenant]
	if !ok || !t.Enabled || t.Phase == TenantDeleted || t.Phase == TenantRetiring && action != Read && !cleanup {
		return ErrDenied
	}
	switch action {
	case Read, CallService, ManageNetwork, Deploy, ManageSecrets, ManageVolumes, ManageRoutes, ManageServices, ManageCD, ManageRegistry, ManageTrust, ManageMembers:
	default:
		return ErrDenied
	}
	if node != "" && !slices.Contains(t.AllowedNodes, node) {
		return ErrDenied
	}
	if u.SystemAdmin {
		return nil
	}
	m, ok := c.members[memberKey(tenant, actor)]
	if !ok || !m.Enabled || m.Role != Manager && !(m.Role == Viewer && action == Read) {
		return ErrDenied
	}
	return nil
}

// PutUser requires a currently authenticated system administrator, not a role
// string supplied by a YAML file or by an unverified client payload.
//
// With expected 0 it creates the account: the whole first record, with its
// first login methods. On an existing account it changes only Username,
// Enabled and SystemAdmin: u carries no Credentials, Operations or
// AutomationOnly (those change with add-credential, disable-credential and
// set-account-scope), and something must change.
func (c Catalog) PutUser(actor string, expected uint64, u User) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	old, exists := c.users[u.ID]
	if !exists {
		if c.bringsCompat(u) {
			return c, ErrInvalid
		}
		return c.replaceUser(expected, u)
	}
	if old.Revision != expected {
		return c, ErrConflict
	}
	if u.Credentials != nil || u.Operations != nil || u.AutomationOnly || u.Revision != 0 || u.Username == old.Username && u.Enabled == old.Enabled && u.SystemAdmin == old.SystemAdmin {
		return c, ErrInvalid
	}
	next := old
	next.Username, next.Enabled, next.SystemAdmin, next.Revision = u.Username, u.Enabled, u.SystemAdmin, 0
	return c.replaceUser(expected, next)
}

// replaceUser retains one validation/publication boundary for administrator
// full-account replacement and strictly scoped self-credential edits.
func (c Catalog) replaceUser(expected uint64, u User) (Catalog, error) {
	return c.putUser(expected, u, false)
}

// putUser is replaceUser; recoveryTransition is set only by the recovery
// card transitions (recovery_cards.go), the one place a card's state, a
// new card on an account that already had credentials, or a root request
// may change.
func (c Catalog) putUser(expected uint64, u User, recoveryTransition bool) (Catalog, error) {
	old, existed := c.users[u.ID]
	if expected != old.Revision {
		return c, ErrConflict
	}
	if !validUser(u) || u.Revision != 0 || len(c.users) >= maxRecords && old.ID == "" || !existed && !c.freshRevisions(u) || !c.credentialRevisions && !c.freshRevisions(u) || !c.recoveryAllowed(u) {
		return c, ErrInvalid
	}
	if !existed && c.UserIDRetired(u.ID) {
		return c, ErrUserIDRetired
	}
	if !recoveryTransition && !c.recoveryUnchanged(old, existed, u) {
		return c, ErrDenied
	}
	u.PrimarySeen = c.primarySeen(old, u)
	for id, v := range c.users {
		if id != u.ID && v.Username == u.Username {
			return c, ErrConflict
		}
	}
	if old.Enabled && old.SystemAdmin && (!u.Enabled || !u.SystemAdmin) {
		admins := 0
		for _, v := range c.users {
			if v.Enabled && v.SystemAdmin {
				admins++
			}
		}
		if admins < 2 {
			return c, ErrDenied
		}
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	u.Revision = n.revision
	u.Credentials = ownCredentials(u.Credentials)
	u.Operations = slices.Clone(u.Operations)
	slices.Sort(u.Operations)
	n.stampRevisions(old, existed, &u)
	n.users[u.ID] = u
	// A new account (auth) revision invalidates every prior signed session.
	// Only then is it safe to reclaim that account's revocation tombstones.
	if !existed || n.authRevision(u) != c.authRevision(old) {
		for id, r := range n.revocations {
			if r.User == u.ID {
				delete(n.revocations, id)
			}
		}
	}
	if n.ValidateNodeCLI() != nil {
		return c, ErrDenied
	}
	return n, nil
}
func (c Catalog) CreateTenant(actor, id string, expected uint64) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	if !identifier(id) || expected != 0 || len(c.tenants) >= maxRecords {
		return c, ErrInvalid
	}
	if _, ok := c.tenants[id]; ok {
		return c, ErrConflict
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	n.tenants[id] = Tenant{ID: id, Revision: n.revision, Enabled: true, Phase: TenantActive, ImageSources: []TrustRule{{Registry: "docker.io", Repository: "**"}}}
	return n, nil
}

// TenantAdoption is what an export carries of a tenant (never its revision,
// phase or retirement: the new cluster makes it Active).
type TenantAdoption struct {
	ID           string
	AllowedNodes []string
	ImageSources []TrustRule
}

// AdoptStatusOfTenant says what the catalog holds for tenant id: "none", "same"
// (adopted from this export digest) or "other" (it exists, created here or
// adopted from another export).
func (c Catalog) AdoptStatusOfTenant(id, digest string) string {
	t, ok := c.tenants[id]
	switch {
	case !ok:
		return "none"
	case t.Adopted != nil && t.Adopted.ExportDigest == digest:
		return "same"
	}
	return "other"
}

// AdoptTenant registers an exported tenant as Active with its allowed nodes and
// image sources. It never replaces an existing tenant (ErrConflict): adopt does
// not create over what is there, and an existing tenant is never taken over.
// The caller checks that the nodes exist and that the status is "none".
func (c Catalog) AdoptTenant(actor string, d TenantAdoption, from Adopted) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	if !identifier(d.ID) || from.ExportDigest == "" || len(c.tenants) >= maxRecords || len(d.AllowedNodes) > maxRecords || len(d.ImageSources) > maxRecords {
		return c, ErrInvalid
	}
	if _, ok := c.tenants[d.ID]; ok {
		return c, ErrConflict
	}
	nodes := slices.Sorted(slices.Values(d.AllowedNodes))
	for i, node := range nodes {
		if !identifier(node) || i > 0 && node == nodes[i-1] {
			return c, ErrInvalid
		}
	}
	canonicalRules := CanonicalTrustRules
	if !c.trustPrefixes {
		canonicalRules = CanonicalTrust
	}
	rules, err := canonicalRules(d.ImageSources)
	if err != nil {
		return c, err
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	from.Left = n.revision
	n.tenants[d.ID] = Tenant{ID: d.ID, Revision: n.revision, Enabled: true, Phase: TenantActive, AllowedNodes: nodes, ImageSources: rules, Adopted: &from}
	return n, nil
}

// ReplaceAdoptedTenant takes the tenant a later export carries differently
// over: its servers and image sources become the later export's. It replaces
// only the adoption it names (replaces is the digest the tenant was adopted
// from) and only while the tenant is as that adoption left it (its revision is
// the one recorded in Left, it is enabled and active): a tenant changed here
// (servers, trust, turned off, retiring) is ErrChangedHere and stays. An older
// export than the recorded one is ErrOlderExport.
func (c Catalog) ReplaceAdoptedTenant(actor string, d TenantAdoption, replaces string, from Adopted) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	old, ok := c.tenants[d.ID]
	if !ok || old.Adopted == nil || old.Adopted.ExportDigest != replaces {
		return c, ErrNotAdopted
	}
	if from.OldRevision < old.Adopted.OldRevision {
		return c, ErrOlderExport
	}
	if old.Adopted.Left == 0 || old.Revision != old.Adopted.Left || !old.Enabled || old.Phase != TenantActive || old.Retirement != nil {
		return c, ErrChangedHere
	}
	if from.ExportDigest == "" || len(d.AllowedNodes) > maxRecords || len(d.ImageSources) > maxRecords {
		return c, ErrInvalid
	}
	nodes := slices.Sorted(slices.Values(d.AllowedNodes))
	for i, node := range nodes {
		if !identifier(node) || i > 0 && node == nodes[i-1] {
			return c, ErrInvalid
		}
	}
	canonicalRules := CanonicalTrustRules
	if !c.trustPrefixes {
		canonicalRules = CanonicalTrust
	}
	rules, err := canonicalRules(d.ImageSources)
	if err != nil {
		return c, err
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	from.Left = n.revision
	old.Revision, old.AllowedNodes, old.ImageSources, old.Adopted = n.revision, nodes, rules, &from
	n.tenants[d.ID] = old
	return n, nil
}

// SetNodes is ChangeNodes for a caller that holds the whole wanted list
// (fixtures and tests). It computes the delta from the current list; the
// set-nodes action itself carries only Add and Remove.
func (c Catalog) SetNodes(actor, tenant string, expected uint64, nodes []string) (Catalog, error) {
	t, ok := c.tenants[tenant]
	if !ok {
		return c, ErrDenied
	}
	var add, remove []string
	for _, n := range nodes {
		if !slices.Contains(t.AllowedNodes, n) && !slices.Contains(add, n) {
			add = append(add, n)
		}
	}
	for _, n := range t.AllowedNodes {
		if !slices.Contains(nodes, n) {
			remove = append(remove, n)
		}
	}
	if len(add)+len(remove) == 0 {
		if !c.SystemAllowed(actor) || t.Phase != TenantActive {
			return c, ErrDenied
		}
		if t.Revision != expected {
			return c, ErrConflict
		}
		return c, nil
	}
	return c.ChangeNodes(actor, tenant, expected, add, remove)
}

// ChangeNodes adds and removes servers a tenant may use. Expected is the
// tenant revision. Adding a server the tenant already has, or removing one it
// does not have, is a conflict: the caller saw an older list.
func (c Catalog) ChangeNodes(actor, tenant string, expected uint64, add, remove []string) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	t, ok := c.tenants[tenant]
	if !ok || t.Phase != TenantActive {
		return c, ErrDenied
	}
	if t.Revision != expected {
		return c, ErrConflict
	}
	if len(add) == 0 && len(remove) == 0 {
		return c, ErrInvalid
	}
	for _, list := range [][]string{add, remove} {
		sorted := slices.Sorted(slices.Values(list))
		for i, node := range sorted {
			if !identifier(node) || i > 0 && node == sorted[i-1] {
				return c, ErrInvalid
			}
		}
	}
	nodes := slices.Clone(t.AllowedNodes)
	for _, node := range remove {
		i := slices.Index(nodes, node)
		if i < 0 {
			return c, ErrConflict
		}
		nodes = slices.Delete(nodes, i, i+1)
	}
	for _, node := range add {
		if slices.Contains(remove, node) {
			return c, ErrInvalid
		}
		if slices.Contains(t.AllowedNodes, node) {
			return c, ErrConflict
		}
		nodes = append(nodes, node)
	}
	slices.Sort(nodes)
	if len(nodes) > maxRecords {
		return c, ErrInvalid
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	t.AllowedNodes = nodes
	t.Revision = n.revision
	n.tenants[tenant] = ownTenant(t)
	return n, nil
}
func (c Catalog) SetMembership(actor string, expected uint64, m Membership) (Catalog, error) {
	if c.Authorize(actor, m.Tenant, ManageMembers, "") != nil {
		old, exists := c.members[memberKey(m.Tenant, m.User)]
		if m.Enabled || !exists || m.Role != old.Role || c.AuthorizeCleanup(actor, m.Tenant, ManageMembers) != nil {
			return c, ErrDenied
		}
	}
	if _, ok := c.users[m.User]; !ok {
		return c, ErrDenied
	}
	k := memberKey(m.Tenant, m.User)
	old := c.members[k]
	if expected != old.Revision {
		return c, ErrConflict
	}
	if m.Revision != 0 || m.Role != Manager && m.Role != Viewer || len(c.members) >= maxRecords && old.Revision == 0 {
		return c, ErrInvalid
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	m.Revision = n.revision
	n.members[k] = m
	return n, nil
}

// ChangeTrust adds and removes image trust rules of one tenant. Expected is
// the tenant revision. A rule added that is already trusted, or removed that
// is not, is a conflict: the caller saw an older list.
func (c Catalog) ChangeTrust(actor, tenant string, expected uint64, add, remove []TrustRule) (Catalog, error) {
	if c.Authorize(actor, tenant, ManageTrust, "") != nil {
		return c, ErrDenied
	}
	t := c.tenants[tenant]
	if expected != t.Revision {
		return c, ErrConflict
	}
	if len(add) == 0 && len(remove) == 0 {
		return c, ErrInvalid
	}
	// An added prefix needs WithTrustPrefixes (image-trust-prefix-v1);
	// without it this is the strict check an old build made, at the same
	// point, so the refusal keeps its code.
	canonicalAdd := CanonicalTrust
	if c.trustPrefixes {
		canonicalAdd = CanonicalTrustRules
	}
	add, err := canonicalAdd(add)
	if err != nil {
		return c, err
	}
	remove, err = CanonicalTrustRules(remove)
	if err != nil {
		return c, err
	}
	rules := slices.Clone(t.ImageSources)
	for _, r := range remove {
		i := slices.Index(rules, r)
		if i < 0 {
			return c, ErrConflict
		}
		rules = slices.Delete(rules, i, i+1)
	}
	for _, r := range add {
		if slices.Contains(t.ImageSources, r) {
			return c, ErrConflict
		}
		if slices.Contains(remove, r) {
			return c, ErrInvalid
		}
		rules = append(rules, r)
	}
	if rules, err = CanonicalTrustRules(rules); err != nil {
		return c, err
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	t.ImageSources = rules
	t.Revision = n.revision
	n.tenants[tenant] = ownTenant(t)
	return n, nil
}

// VisibleTenants returns owned, sorted records, including implicit admin scope.
func (c Catalog) VisibleTenants(actor string) []Tenant {
	var result []Tenant
	for id, t := range c.tenants {
		if c.Authorize(actor, id, Read, "") == nil {
			result = append(result, ownTenant(t))
		}
	}
	slices.SortFunc(result, func(a, b Tenant) int { return strings.Compare(a.ID, b.ID) })
	return result
}

type catalogRecord struct {
	VolumeFiles []VolumeFileFolderGrant `json:",omitempty"`
	Schema      uint8
	Revision    uint64
	Anchor      [32]byte
	Users       []User
	Tenants     []Tenant
	Members     []Membership
	Revocations []Revocation
	NodeCLI     *NodeCLIPolicy `json:",omitempty"`
	Clock       *ClockPolicy   `json:",omitempty"`
	Access      *AccessPolicy  `json:",omitempty"`
	VPS         *VPSPolicy     `json:",omitempty"`
	// CredentialRevisions: per-credential revisions are on.
	CredentialRevisions bool `json:",omitempty"`
	// RecoveryCards: recovery cards are on.
	RecoveryCards bool `json:",omitempty"`
	// DeletedUsers: tombstones of deleted accounts, in ID order.
	DeletedUsers []DeletedUser `json:",omitempty"`
	// AdoptedSettings: provenance of the adopted settings, by Target.
	AdoptedSettings []AdoptedSetting `json:",omitempty"`
}

func (c Catalog) Encode() ([]byte, error) {
	r := catalogRecord{Schema: 1, Revision: c.revision, Anchor: c.anchor, VolumeFiles: slices.Clone(c.volumeFiles), CredentialRevisions: c.credentialRevisions, RecoveryCards: c.recoveryCards, AdoptedSettings: slices.Clone(c.adoptedSettings)}
	if c.nodeCLI.Revision != 0 {
		policy := c.nodeCLI
		r.NodeCLI = &policy
	}
	if c.clock.Revision != 0 {
		clock := c.clock
		r.Clock = &clock
	}
	if c.access.Revision != 0 {
		policy := c.access
		r.Access = &policy
	}
	if c.vps.Revision != 0 {
		policy := c.vps
		r.VPS = &policy
	}
	for _, v := range c.users {
		v.Credentials = ownCredentials(v.Credentials)
		slices.SortFunc(v.Credentials, func(a, b Credential) int { return strings.Compare(a.ID, b.ID) })
		r.Users = append(r.Users, v)
	}
	for _, v := range c.tenants {
		r.Tenants = append(r.Tenants, ownTenant(v))
	}
	for _, v := range c.members {
		r.Members = append(r.Members, v)
	}
	slices.SortFunc(r.Users, func(a, b User) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(r.Tenants, func(a, b Tenant) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(r.Members, func(a, b Membership) int {
		return strings.Compare(memberKey(a.Tenant, a.User), memberKey(b.Tenant, b.User))
	})
	for _, v := range c.revocations {
		r.Revocations = append(r.Revocations, v)
	}
	slices.SortFunc(r.Revocations, func(a, b Revocation) int {
		return strings.Compare(memberKey(a.User, a.Session), memberKey(b.User, b.Session))
	})
	if len(c.deleted) != 0 {
		r.DeletedUsers = c.deletedRecords()
	}
	return json.Marshal(r)
}

// Decode validates canonical snapshots before making their policy available.
func Decode(b []byte) (Catalog, error) {
	var r catalogRecord
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil {
		return Catalog{}, ErrInvalid
	}
	c, err := fromRecord(r)
	if err != nil {
		return Catalog{}, err
	}
	canonical, err := c.Encode()
	if err != nil || !bytes.Equal(canonical, b) {
		return Catalog{}, ErrInvalid
	}
	return c, nil
}

// fromRecord checks every record and every cross-record rule of a catalog
// and builds it. Decode and DecodeRows share it.
func fromRecord(r catalogRecord) (Catalog, error) {
	if r.Schema != 1 || len(r.Users) > maxRecords || len(r.Tenants) > maxRecords || len(r.Members) > maxRecords || len(r.Revocations) > maxRecords || len(r.VolumeFiles) > maxRecords {
		return Catalog{}, ErrInvalid
	}
	c := Catalog{revision: r.Revision, anchor: r.Anchor, users: map[string]User{}, tenants: map[string]Tenant{}, members: map[string]Membership{}, revocations: map[string]Revocation{}, credentialRevisions: r.CredentialRevisions, recoveryCards: r.RecoveryCards}
	if r.RecoveryCards && !r.CredentialRevisions {
		return Catalog{}, ErrInvalid
	}
	if r.NodeCLI != nil {
		if r.NodeCLI.Revision == 0 {
			return Catalog{}, ErrInvalid
		}
		c.nodeCLI = *r.NodeCLI
	}
	if r.Clock != nil {
		if r.Clock.Revision == 0 || r.Clock.Revision > r.Revision || !ValidClockSkew(r.Clock.SkewSeconds) {
			return Catalog{}, ErrInvalid
		}
		c.clock = *r.Clock
	}
	if r.Access != nil {
		if r.Access.Revision == 0 || r.Access.Revision > r.Revision || !r.Access.Valid() {
			return Catalog{}, ErrInvalid
		}
		c.access = *r.Access
	}
	if r.VPS != nil {
		if r.VPS.Revision == 0 || r.VPS.Revision > r.Revision || r.VPS.CreateMinutes > MaxVPSCreateMinutes {
			return Catalog{}, ErrInvalid
		}
		c.vps = *r.VPS
	}
	names := map[string]bool{}
	admins := 0
	for _, u := range r.Users {
		if !validUser(u) || u.Revision == 0 || u.Revision > c.revision || names[u.Username] || !c.storedRevisions(u) || !c.recoveryAllowed(u) {
			return Catalog{}, ErrInvalid
		}
		if _, exists := c.users[u.ID]; exists {
			return Catalog{}, ErrInvalid
		}
		names[u.Username] = true
		c.users[u.ID] = u
		if u.Enabled && u.SystemAdmin {
			admins++
		}
	}
	for _, t := range r.Tenants {
		if !identifier(t.ID) || t.Revision == 0 || t.Revision > c.revision || len(t.AllowedNodes) > maxRecords || !validRetirement(t) {
			return Catalog{}, ErrInvalid
		}
		if _, exists := c.tenants[t.ID]; exists {
			return Catalog{}, ErrInvalid
		}
		for i, node := range t.AllowedNodes {
			if !identifier(node) || i > 0 && node <= t.AllowedNodes[i-1] {
				return Catalog{}, ErrInvalid
			}
		}
		trust, err := CanonicalTrustRules(t.ImageSources)
		if err != nil || !slices.Equal(trust, t.ImageSources) {
			return Catalog{}, ErrInvalid
		}
		c.tenants[t.ID] = t
	}
	for _, m := range r.Members {
		t, tenant := c.tenants[m.Tenant]
		_, user := c.users[m.User]
		k := memberKey(m.Tenant, m.User)
		if !tenant || t.Phase == TenantDeleted || !user || m.Role != Manager && m.Role != Viewer || m.Revision == 0 || m.Revision > c.revision {
			return Catalog{}, ErrInvalid
		}
		if _, exists := c.members[k]; exists {
			return Catalog{}, ErrInvalid
		}
		c.members[k] = m
	}
	for _, v := range r.Revocations {
		u, exists := c.users[v.User]
		k := memberKey(v.User, v.Session)
		if !exists || !identifier(v.Session) || v.AccountRevision != c.authRevision(u) || v.Revision == 0 || v.Revision > c.revision {
			return Catalog{}, ErrInvalid
		}
		if _, exists := c.revocations[k]; exists {
			return Catalog{}, ErrInvalid
		}
		c.revocations[k] = v
	}
	c.deleted = map[string]uint64{}
	if !slices.IsSortedFunc(r.DeletedUsers, func(a, b DeletedUser) int { return strings.Compare(a.ID, b.ID) }) || c.loadDeleted(r.DeletedUsers) != nil {
		return Catalog{}, ErrInvalid
	}
	lastFile := ""
	for _, g := range r.VolumeFiles {
		if !g.valid() || g.Revision == 0 || g.Revision > c.revision || g.key() <= lastFile {
			return Catalog{}, ErrInvalid
		}
		if _, ok := c.tenants[g.Tenant]; !ok {
			return Catalog{}, ErrInvalid
		}
		if _, ok := c.users[g.User]; !ok {
			return Catalog{}, ErrInvalid
		}
		c.volumeFiles = append(c.volumeFiles, g)
		lastFile = g.key()
	}

	if !validAdoptedSettings(r.AdoptedSettings) {
		return Catalog{}, ErrInvalid
	}
	c.adoptedSettings = slices.Clone(r.AdoptedSettings)

	if c.ValidateNodeCLI() != nil {
		return Catalog{}, ErrInvalid
	}
	if c.AwaitingAdmin() {
		if c.revision != 0 || len(c.users)+len(c.tenants)+len(c.members)+len(c.revocations)+len(c.volumeFiles) != 0 {
			return Catalog{}, ErrInvalid
		}
	} else if admins == 0 {
		return Catalog{}, ErrInvalid
	}
	return c, nil
}
