// SPDX-License-Identifier: Apache-2.0

// Package control joins reusable policy cores to the committed FSM metadata.
// It has no clocks, credentials, network, native effects or separate database.
package control

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

const CatalogKey = "control/access"

var ErrCatalog = errors.New("invalid committed control catalog")

// invariantFailure is ErrCatalog with a fixed name for the invariant it broke,
// so ValidateStage can say which one. It never carries state or input text.
type invariantFailure string

func (r invariantFailure) Error() string        { return ErrCatalog.Error() }
func (r invariantFailure) Is(target error) bool { return target == ErrCatalog }

type Policy struct {
	Cluster, BootstrapKey [32]byte
	Issuers               [][32]byte
	TrustRoot             [32]byte
	Genesis               config.Peer
	// grantRead lets a node-side read (a permit) apply the
	// AppGatewayConsumerV1 verdict as soon as every member has the feature,
	// before an applied entry records it. Never set where an entry is
	// applied: the replicated verdict is the state's (gatewayConsumersUsed).
	grantRead bool
	// absentRead is grantRead for AppFollowedAbsentV1.
	absentRead bool
	// why, when set, receives the check that made appsCheckpoint refuse
	// (ExplainAppReduce). It never changes a verdict.
	why *string
}

// ForReads returns p for permit reads that may use the cluster's feature
// view (on: every member has buildinfo.AppGatewayConsumerV1).
func (p Policy) ForReads(on bool) Policy {
	p.grantRead = on
	return p
}

// ForAbsentReads is ForReads for buildinfo.AppFollowedAbsentV1.
func (p Policy) ForAbsentReads(on bool) Policy {
	p.absentRead = on
	return p
}

// readProjection is a copy of a borrowed projection under the read verdict.
func (p Policy) readProjection(projection ResourceProjection) ResourceProjection {
	if p.grantRead {
		projection.GrantDemand = true
	}
	if p.absentRead {
		projection.AbsentDemand = true
	}
	return projection
}

// ID binds the activated checkpoint/reducer policy into the engine's root
// identity. A restart cannot silently disable the reducer or change its anchor.
func (p Policy) ID() [32]byte {
	b := append([]byte("sfc-access-catalog-policy-1\x00"), p.Cluster[:]...)
	b = append(b, p.BootstrapKey[:]...)

	b = append(b, []byte("/managed-root-1/")...)
	return sha256.Sum256(append(b, p.TrustRoot[:]...))
}

// Change.Principal is only a selection hint. Reduce requires the authenticated
// full-key Command.Actor to match that current user's enabled private key. The
// user session/password/token adapter is a separate admission boundary.
type Change struct {
	Schema    uint8
	Action    string
	Principal string
	Expected  uint64
	Payload   json.RawMessage
}

type TenantID struct{ ID string }

// NodeChange adds and removes servers a tenant may use (set-nodes).
// Expected is the tenant revision.
type NodeChange struct {
	Tenant string
	Add    []string `json:",omitempty"`
	Remove []string `json:",omitempty"`
}

// NodeChangeTo is the change that turns the servers a tenant has into want.
func NodeChangeTo(tenant string, have, want []string) NodeChange {
	c := NodeChange{Tenant: tenant}
	for _, n := range want {
		if !slices.Contains(have, n) && !slices.Contains(c.Add, n) {
			c.Add = append(c.Add, n)
		}
	}
	for _, n := range have {
		if !slices.Contains(want, n) {
			c.Remove = append(c.Remove, n)
		}
	}
	return c
}

// TrustChange adds and removes a tenant's image trust rules (set-trust).
// Expected is the tenant revision.
type TrustChange struct {
	Tenant string
	Add    []access.TrustRule `json:",omitempty"`
	Remove []access.TrustRule `json:",omitempty"`
}
type SessionRevocation struct{ User, Session string }

func ChangeBytes(action, principal string, expected uint64, payload any) ([]byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Change{1, action, principal, expected, b})
}

func canonical(raw []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return ErrCatalog
	}
	b, err := json.Marshal(target)
	if err != nil || !bytes.Equal(raw, b) {
		return ErrCatalog
	}
	return nil
}

// Catalog reads the catalog rows and checks them against their head. An
// absent head is a blank, unconsumed bootstrap anchor.
func (p Policy) Catalog(s state.State) (access.Catalog, error) {
	if p.Cluster == ([32]byte{}) || p.BootstrapKey == ([32]byte{}) {
		return access.Catalog{}, ErrCatalog
	}
	c, found, err := p.storedCatalog(s)
	if err != nil {
		return access.Catalog{}, err
	}
	if !found {
		return access.New(p.BootstrapKey)
	}
	if c.NodeCLI().DisableNodeCLIOperation {
		c, err = p.nodeKeyContext(s, c)
		if err != nil || c.ValidateNodeCLI() != nil {
			return access.Catalog{}, ErrCatalog
		}
	}
	return c, nil
}
func (p Policy) Validate(before, after state.State, command state.Command) error {
	_, err := p.validateStage(before, after, command)
	return err
}

// ValidateStage is Validate that also names the first check that refuses
// after, or "" when it passes. Local diagnostics only; same verdict.
func (p Policy) ValidateStage(before, after state.State, command state.Command) (string, error) {
	stage, err := p.validateStage(before, after, command)
	var reason invariantFailure
	if errors.As(err, &reason) {
		stage += "/" + string(reason)
	}
	return stage, err
}

// reused names a tenant that c creates over a deleted one.
func (p Policy) checkpoint(s state.State, c access.Catalog, reused ...string) (map[string][]byte, state.Code) {
	writes, code := p.catalogRowWrites(s, c)
	if code != state.Applied {
		return writes, code
	}
	gone, code := tenantGoneWrites(p, s, c, tenantGoneBooks)
	if code != state.Applied {
		return nil, code
	}
	for key, value := range gone {
		if writes == nil {
			writes = map[string][]byte{}
		}
		writes[key] = value
	}
	if !s.Object(ResourcesKey).Present {
		return writes, code
	}
	resources, err := p.Resources(s)
	if err != nil {
		return nil, state.Invalid
	}
	networks, err := resources.Networks.RevokeUnauthorized(c)
	if err != nil {
		return nil, state.Invalid
	}
	changed := networks.Revision() != resources.Networks.Revision()
	for _, id := range reused {
		quotas, dropped, err := resources.Quotas.WithoutTenant(id)
		if err != nil {
			return nil, state.Invalid
		}
		resources.Quotas, changed = quotas, changed || dropped
	}
	if !changed {
		return writes, code
	}
	resources.Networks = networks
	derived, code := p.resourceCheckpoint(s, resources)
	if code != state.Applied {
		return nil, code
	}
	for key, value := range derived {
		writes[key] = value
	}
	return writes, state.Applied
}

func currentUserKey(c access.Catalog, id string, key [32]byte) bool {
	u, exists := c.User(id)
	if !exists || !u.Enabled {
		return false
	}
	for _, credential := range u.Credentials {
		if credential.Enabled && credential.Method == access.PrivateKey && credential.PublicKey == key {
			return true
		}
	}
	return false
}

// Reduce calls the SAME access functions as the E0 mocks. Bootstrap proof and
// user key admission use the original authenticated Command.Actor, never a
// user/role string copied unchecked from Change.Payload.
func (p Policy) Reduce(s state.State, command state.Command) (map[string][]byte, state.Code) {
	if reason := p.signedBeforeTenant(s, command); reason != "" {
		return state.Refuse(reason)
	}
	if book, ok := bookFor(command.Key); ok {
		return book.Reduce(p, s, command)
	}
	if command.Kind == state.ModuleWindow {
		return p.reduceStorage(s, command)
	}
	return nil, state.Invalid
}

// reduceCatalog applies a Module command on the access catalog (CatalogKey).
func (p Policy) reduceCatalog(s state.State, command state.Command) (map[string][]byte, state.Code) {
	current, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	p = current
	selfPassword := command.Uses(buildinfo.From(buildinfo.AccountSelfPasswordV1))
	c, err := p.Catalog(s)
	var change Change
	if err != nil {
		return nil, state.Invalid
	}
	// The 0.1.0 baseline account rules (buildinfo.Baseline): every catalog
	// entry turns them on, in the same write as its change.
	c = c.WithCredentialRevisions().WithRecoveryCards().WithTrustPrefixes().WithCompatTokens().WithCompatPairs().WithCompatFederation()
	if strings.HasPrefix(command.Actor, "user/") {
		op, err := p.Operation(c, command, false)
		if err != nil || p.authorizeChange(s, c, op) != nil {
			return nil, state.Forbidden
		}
		change = op.Change
	} else {
		if c.NodeCLI().DisableNodeCLIOperation {
			return nil, state.Forbidden
		}
		if canonical([]byte(command.Value), &change) != nil || change.Schema != 1 {
			return nil, state.Invalid
		}
		var key [32]byte
		decoded, err := hex.DecodeString(command.Actor)
		if err != nil || len(decoded) != len(key) || hex.EncodeToString(decoded) != command.Actor {
			return nil, state.Forbidden
		}
		copy(key[:], decoded)
		if change.Action != "enroll" && !currentUserKey(c, change.Principal, key) {
			return nil, state.Forbidden
		}
		return p.applyChange(s, c, change, selfPassword, key)
	}
	op, err := p.Operation(c, command, false)
	if err != nil {
		return nil, state.Forbidden
	}
	if change.Action == ExportableAction && !exportableFeature(command) {
		// The feature is the proof that every member checks the setting.
		return nil, state.Forbidden
	}
	if p.reusesTenantName(c, command, change) {
		var v TenantID
		_ = canonical(change.Payload, &v)
		return p.recreateTenant(s, c, change, v.ID, op.At)
	}
	if change.Action == VPSCreateTimeoutAction && !vpsCreateTimeoutFeature(command) {
		// The feature is the proof that every member checks the setting.
		return nil, state.Forbidden
	}
	if vpnKeyRefused(change.Action, command) {
		return nil, state.Forbidden
	}
	return p.applyChange(s, c, change, selfPassword, [32]byte{}, &op)
}

func (p Policy) applyChange(s state.State, c access.Catalog, change Change, selfPassword bool, key [32]byte, origin ...*UserOperation) (map[string][]byte, state.Code) {
	var err error
	var retirementEvidence map[string][]byte
	beforeCatalog := c
	switch change.Action {
	case "set-node-cli-policy":
		var v NodeCLIChange
		if key != ([32]byte{}) || canonical(change.Payload, &v) != nil {
			return nil, state.Forbidden
		}
		c, err = p.nodeKeyContext(s, c)
		if err == nil {
			c, err = c.SetNodeCLI(change.Principal, change.Expected, v.DisableNodeCLIOperation)
		}
	case ClockSkewAction:
		var v ClockSkewChange
		if key != ([32]byte{}) || canonical(change.Payload, &v) != nil {
			return nil, state.Forbidden
		}
		c, err = c.SetClockSkew(change.Principal, change.Expected, v.Seconds)
	case ExportableAction:
		var v access.ExportPolicyChange
		if key != ([32]byte{}) || canonical(change.Payload, &v) != nil {
			return nil, state.Forbidden
		}
		c, err = c.SetExportable(change.Principal, change.Expected, v.On)
	case VPSCreateTimeoutAction:
		var v access.VPSPolicyChange
		if key != ([32]byte{}) || canonical(change.Payload, &v) != nil {
			return nil, state.Forbidden
		}
		c, err = c.SetVPSCreateMinutes(change.Principal, change.Expected, v.CreateMinutes)
	case AccessPolicyAction:
		var v access.AccessPolicyChange
		if key != ([32]byte{}) || canonical(change.Payload, &v) != nil {
			return nil, state.Forbidden
		}
		c, err = c.SetAccessPolicy(change.Principal, change.Expected, v)
	case "enroll":
		var u access.User
		if change.Principal != "" || change.Expected != 0 || canonical(change.Payload, &u) != nil {
			return nil, state.Invalid
		}
		c, err = c.Enroll(key, u)
	case "add-credential":
		var v access.CredentialAddition
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		if len(origin) == 1 && origin[0] != nil && access.IsRecoverySession(origin[0].Session) {
			// A recovery session adds its own key, one at most.
			if err = c.RecoveryAdditionAllowed(change.Principal, access.PrivateKey); err != nil || v.User != change.Principal || v.RecoveryCard != nil {
				return nil, state.Forbidden
			}
		}
		c, err = c.AddCredential(change.Principal, p.Cluster, change.Expected, v)
	case "disable-credential":
		var v access.CredentialDisable
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		if len(origin) == 1 && origin[0] != nil && access.IsRecoverySession(origin[0].Session) {
			// A card's recovery session turns off its own lost methods.
			c, err = c.DisableRecoveredCredential(change.Principal, change.Expected, v)
		} else {
			c, err = c.DisableCredential(change.Principal, change.Expected, v)
		}
	case "volume-file-grant", "volume-file-revoke":
		var g access.VolumeFileFolderGrant
		if canonical(change.Payload, &g) != nil {
			return nil, state.Invalid
		}
		v, e := p.Volumes(s)
		if e != nil {
			return nil, state.Invalid
		}
		row, ok := v.entries[volumes.Scope{Tenant: g.Tenant, App: g.App, ID: g.Volume}.Key()]
		if !ok || row.State.Deleted() {
			return nil, state.ConditionFailed
		}
		c, err = c.SetVolumeFileGrant(change.Principal, change.Expected, g, change.Action == "volume-file-revoke")
	case DeleteUserAction:
		var v access.UserDelete
		if key != ([32]byte{}) || len(origin) != 1 || origin[0] == nil {
			// Only a signed operation of a session deletes an account.
			return nil, state.Forbidden
		}
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.DeleteUser(change.Principal, v.User, change.Expected)
	case "put-user":
		var u access.User
		if canonical(change.Payload, &u) != nil {
			return nil, state.Invalid
		}
		c, err = c.PutUser(change.Principal, change.Expected, u)
	case "set-account-scope":
		var q access.AccountScope
		if canonical(change.Payload, &q) != nil {
			return nil, state.Invalid
		}
		c, err = c.SetAccountScope(change.Principal, change.Expected, q)
	case "issue-initial-credential":
		if key != ([32]byte{}) {
			return nil, state.Forbidden
		}
		recovery := len(origin) == 1 && origin[0] != nil && access.IsRecoverySession(origin[0].Session)
		c, err = p.installInitialCredential(s, c, change, recovery, selfPassword)
	case SetCompatPasswordAction:
		if key != ([32]byte{}) || len(origin) != 1 || origin[0] == nil {
			return nil, state.Forbidden
		}
		c, err = p.installCompatPassword(s, c, change, origin[0].At)
	case AddCompatTokenAction:
		var v access.CompatTokenChange
		if key != ([32]byte{}) || len(origin) != 1 || origin[0] == nil {
			return nil, state.Forbidden
		}
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.AddCompatToken(change.Principal, change.Expected, origin[0].At, v)
	case AddVPNKeyAction:
		var v access.VPNKeyChange
		if key != ([32]byte{}) || len(origin) != 1 || origin[0] == nil {
			return nil, state.Forbidden
		}
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.AddVPNKey(change.Principal, change.Expected, origin[0].At, v)
	case DeleteVPNKeyAction:
		var v access.VPNKeyDelete
		if key != ([32]byte{}) {
			return nil, state.Forbidden
		}
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.DeleteVPNKey(change.Principal, change.Expected, v)
	case AddCompatFederationAction:
		var v access.CompatFederationChange
		if key != ([32]byte{}) || len(origin) != 1 || origin[0] == nil {
			return nil, state.Forbidden
		}
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.AddCompatFederation(change.Principal, change.Expected, origin[0].At, v)
	case ChangeCompatFederationKeysAction:
		var v access.CompatFederationKeys
		if key != ([32]byte{}) {
			return nil, state.Forbidden
		}
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.ChangeCompatFederationKeys(change.Principal, change.Expected, v)
	case DeleteCompatCredentialAction:
		var v access.CompatCredentialDelete
		if key != ([32]byte{}) {
			return nil, state.Forbidden
		}
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.DeleteCompatCredential(change.Principal, change.Expected, v)
	case "create-tenant":
		var v TenantID
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.CreateTenant(change.Principal, v.ID, change.Expected)
	case "begin-tenant-retirement", "finish-tenant-retirement":
		var selection TenantRetirementSelection
		if canonical(change.Payload, &selection) != nil || selection.Tenant == "" || selection.Operation == "" {
			return nil, state.Invalid
		}
		var targets []access.RetirementTarget
		targets, err = p.tenantInventory(s, selection.Tenant, change.Action == "begin-tenant-retirement")
		if err == nil && change.Action == "begin-tenant-retirement" {
			c, err = c.BeginTenantRetirement(change.Principal, selection.Tenant, selection.Operation, p.Cluster, change.Expected, targets)
			if err == nil {
				tenant, _ := c.Tenant(selection.Tenant)
				r := tenant.Retirement
				raw, marshalErr := json.Marshal(tenantRetirementEvidence{Schema: 1, Tenant: tenant.ID, Operation: r.Operation, StartedRevision: r.StartedRevision, Targets: r.Targets})
				key := tenantRetirementEvidenceKey(tenant.ID, r.Operation)
				if marshalErr != nil || s.Object(key).Revision != 0 {
					return nil, state.Invalid
				}
				var code state.Code
				retirementEvidence, code = writeCheckpoint(s, key, p.Cluster, p.TrustRoot, 1, raw)
				if code != state.Applied {
					return nil, code
				}
			}
		} else if err == nil {
			c, err = c.FinishTenantRetirement(change.Principal, selection.Tenant, selection.Operation, change.Expected, targets)
		}
	case "set-nodes":
		var v NodeChange
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		// Only an added server must exist now; a server that left the
		// cluster can still be removed from the list.
		for _, id := range v.Add {
			if _, e := p.nodeOwner(s, id); e != nil {
				return nil, state.Forbidden
			}
		}
		c, err = c.ChangeNodes(change.Principal, v.Tenant, change.Expected, v.Add, v.Remove)
	case "set-membership":
		var v access.Membership
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.SetMembership(change.Principal, change.Expected, v)
	case "set-trust":
		var v TrustChange
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.ChangeTrust(change.Principal, v.Tenant, change.Expected, v.Add, v.Remove)
	case "revoke-session":
		var v SessionRevocation
		if canonical(change.Payload, &v) != nil {
			return nil, state.Invalid
		}
		c, err = c.RevokeSession(change.Principal, v.User, v.Session, change.Expected)
	default:
		return nil, state.Invalid
	}
	switch {
	case errors.Is(err, access.ErrUserEnabled):
		return nil, state.UserEnabled
	case errors.Is(err, access.ErrUserIDRetired):
		return nil, state.UserIDRetired
	case errors.Is(err, access.ErrTombstonesFull):
		return nil, state.AccountTombstonesFull
	case errors.Is(err, access.ErrCompatTokensFull):
		return nil, state.CompatTokensFull
	case errors.Is(err, access.ErrCompatFederationFull):
		return nil, state.CompatFederationFull
	}
	if errors.Is(err, access.ErrDenied) {
		return nil, state.Forbidden
	}
	if errors.Is(err, access.ErrConflict) {
		return nil, state.ConditionFailed
	}
	if err != nil {
		return nil, state.Invalid
	}
	if key != ([32]byte{}) && p.nodeShellRawCatalogRevokes(s, beforeCatalog, c) {
		return nil, state.ConditionFailed
	}
	// A card a user change brings (an account's first) must already be
	// sealed for exactly that account: the whole change is refused, never
	// the key without its card.
	for _, v := range c.NewRecoveryCards(beforeCatalog) {
		if !p.recoveryCardSealed(s, v.User, v.Card) {
			return nil, state.Forbidden
		}
	}
	writes, code := p.checkpoint(s, c)
	if code != state.Applied {
		return nil, code
	}
	if len(origin) == 1 && origin[0] != nil {
		closed, closeCode := p.nodeShellCatalogRevocations(s, beforeCatalog, c, *origin[0])
		if closeCode != state.Applied {
			return nil, closeCode
		}
		for key, value := range closed {
			writes[key] = value
		}
	}
	for key, value := range retirementEvidence {
		writes[key] = value
	}
	if change.Action == DeleteUserAction {
		var v access.UserDelete
		_ = canonical(change.Payload, &v)
		gone, goneCode := p.deletedUserCredentials(s, v.User)
		if goneCode != state.Applied {
			return nil, goneCode
		}
		for key, value := range gone {
			writes[key] = value
		}
	}
	rows, rowsCode := p.vpnCleanup(s, change, origin)
	if rowsCode != state.Applied {
		// The writes of a refusal carry its reason.
		return rows, rowsCode
	}
	for key, value := range rows {
		writes[key] = value
	}
	return writes, code
}

// catalogBook is the CatalogKey book (books.go).
var catalogBook = Book{
	Key: CatalogKey,
	// Actions are the ones applyChange reduces; an unbooked action still
	// defaults to this root (CommandKey) and applyChange refuses it.
	Actions: []string{
		"set-node-cli-policy", ClockSkewAction, AccessPolicyAction, ExportableAction, VPSCreateTimeoutAction, "enroll", "add-credential", "disable-credential", "volume-file-grant",
		"volume-file-revoke", "put-user", "set-account-scope", "issue-initial-credential", "create-tenant",
		"begin-tenant-retirement", "finish-tenant-retirement", "set-nodes", "set-membership", "set-trust",
		"revoke-session", SetCompatPasswordAction, DeleteCompatCredentialAction, AddCompatTokenAction, AddCompatFederationAction, ChangeCompatFederationKeysAction, DeleteUserAction,
		AddVPNKeyAction, DeleteVPNKeyAction,
	},
	AdmitReport: Policy.admitCatalogReport,
	ReportOnly:  true,
	Events:      catalogEvents,
	Reduce:      byKind(map[state.CommandKind]reducer{state.ModuleReport: Policy.reduceCatalogReport, state.Module: Policy.reduceCatalog}),
}

// reduceCatalogReport applies a node report on the catalog: a recovery
// card report or a tenant retirement report.
func (p Policy) reduceCatalogReport(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if isCompatRefreshReport(cmd.Value) {
		return p.reduceCompatRefreshReport(s, cmd)
	}
	if isRecoveryReport(cmd.Value) {
		return p.reduceRecoveryReport(s, cmd)
	}
	return p.reduceTenantRetirementReport(s, cmd)
}

// admitCatalogReport admits a node report on CatalogKey before it is proposed.
func (p Policy) admitCatalogReport(s state.State, cmd state.Command) error {
	if isCompatRefreshReport(cmd.Value) {
		// Only its shape, signature and reporter: whether the rotation
		// applies is the reducer's, so a refresh that is neither current
		// nor previous gets its typed result (CompatRefreshUnknown).
		var r CompatRefreshReport
		_ = canonical([]byte(cmd.Value), &r)
		resolved, err := p.ResolveCompatRefreshReport(s, r.Reporter, []byte(cmd.Value))
		if err != nil {
			return err
		}
		if resolved != cmd {
			return ErrCatalog
		}
		return nil
	}
	if isRecoveryReport(cmd.Value) {
		var r RecoveryReport
		_ = canonical([]byte(cmd.Value), &r)
		resolved, err := p.ResolveRecoveryReport(s, r.Reporter, []byte(cmd.Value))
		if err != nil {
			return err
		}
		if resolved != cmd {
			return ErrCatalog
		}
		return nil
	}
	var report TenantRetirementReport
	if canonical([]byte(cmd.Value), &report) != nil {
		return ErrCatalog
	}
	resolved, err := p.ResolveTenantRetirementReport(s, report.Proof.Owner, []byte(cmd.Value))
	if err != nil {
		return err
	}
	if resolved != cmd {
		return ErrCatalog
	}
	return nil
}
