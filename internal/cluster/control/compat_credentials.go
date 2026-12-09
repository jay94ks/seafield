// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
)

// Compat passwords (external-compat contract (2), access/compat_credentials.go).
//
// set-compat-password: Payload credentials.CompatFact, Expected the account
// revision the request names. The account itself, with an unscoped
// credentials scope; a voter sealed the verifier first (PrepareCompat) and
// signed the fact.
//
// delete-compat-credential: Payload access.CompatCredentialDelete, Expected
// the account revision. The account itself, a system administrator, or a
// manager of the named tenant (which then only leaves the scope).
//
// X10: both name account-compat-credentials-v1 in their entry (sfcd adds
// it, and the leader refuses them while a member lacks it). The reducer
// takes them only from an entry naming it, so an entry of a build without
// them replays as it did: an unknown action.
const (
	SetCompatPasswordAction      = "set-compat-password"
	DeleteCompatCredentialAction = "delete-compat-credential"
)

// AddCompatTokenAction adds a compat token (access.AddCompatToken):
// Payload access.CompatTokenChange, Expected the account revision. The
// account itself or a system administrator; the requesting client made
// the secret and sends only its digest.
const AddCompatTokenAction = "add-compat-token"

// AddCompatFederationAction adds a compat-federation credential
// (access.AddCompatFederation; Expected = account revision) and
// ChangeCompatFederationKeysAction adds or removes its keys
// (access.ChangeCompatFederationKeys; Expected = that credential's
// Revision). Both only from an entry naming account-compat-federation-v1.
const (
	AddCompatFederationAction        = "add-compat-federation"
	ChangeCompatFederationKeysAction = "change-compat-federation-keys"
)

func compatAction(action string) bool {
	return action == SetCompatPasswordAction || action == DeleteCompatCredentialAction
}

// CompatPasswordAllowed is checked before the voter writes the verifier and
// again before it signs the fact. It is the reducer's own check on the
// current state, at now.
func (p Policy) CompatPasswordAllowed(s state.State, session access.Session, at int64, r credentials.CompatRequest) error {
	p, err := p.Current(s)
	if err != nil || !r.Valid() || r.Cluster != p.Cluster || r.At > at {
		return access.ErrDenied
	}
	users, err := p.Catalog(s)
	if err != nil {
		return err
	}
	if users.AuthorizeCredentialManagement(session, p.Cluster, p.Issuer(session.Issuer), at, r.User) != nil || users.OperationAllowed(session, SetCompatPasswordAction) != nil {
		return access.ErrDenied
	}
	members, err := p.Members(s)
	if err != nil || !members.VoterKey(r.Owner) {
		return access.ErrDenied
	}
	u, ok := users.User(r.User)
	if !ok || u.Username != r.Username || u.Revision != r.ExpectedUserRevision {
		return access.ErrConflict
	}
	// The catalog switch an entry would carry (CatalogFeatures) is not on
	// yet in a cluster that never wrote a catalog entry since the upgrade.
	if !users.CredentialRevisions() {
		users = users.WithCredentialRevisions()
	}
	_, err = users.SetCompatPassword(session.User, u.Revision, at, access.CompatPasswordChange{User: u.ID, Credential: r.CredentialRecord()})
	return err
}

// installCompatPassword applies set-compat-password at the entry's signed
// time at.
func (p Policy) installCompatPassword(s state.State, c access.Catalog, change Change, at int64) (access.Catalog, error) {
	var fact credentials.CompatFact
	if canonical(change.Payload, &fact) != nil || !fact.Verify() || fact.Request.Cluster != p.Cluster || fact.Request.ExpectedUserRevision != change.Expected || fact.Request.User != change.Principal {
		return c, access.ErrInvalid
	}
	members, err := p.Members(s)
	if err != nil || !members.VoterKey(fact.Request.Owner) {
		return c, access.ErrDenied
	}
	if !p.builtinCompatRecord(s, fact.Request) {
		return c, access.ErrConflict
	}
	u, known := c.User(fact.Request.User)
	if !known || u.Username != fact.Request.Username {
		return c, access.ErrConflict
	}
	return c.SetCompatPassword(change.Principal, change.Expected, at, access.CompatPasswordChange{User: u.ID, Credential: fact.Request.CredentialRecord()})
}

// builtinCompatRecord: the sealed verifier is in the builtin store, a
// password record bound to this request and sealed by its owner.
func (p Policy) builtinCompatRecord(s state.State, r credentials.CompatRequest) bool {
	record, found, err := p.BuiltinCredential(s, credentials.BuiltinID(r.Reference()))
	return err == nil && found && record.Reference == r.Reference() && record.Receipt == r.Receipt() && record.User == r.User && record.Credential == r.Credential && record.Method == access.Password && record.At == r.At && record.Sealer == r.Owner && !record.Consumed
}

// authorizeCompat is authorizeChange for the two compat actions.
func (p Policy) authorizeCompat(c access.Catalog, op UserOperation) error {
	issuer := p.Issuer(op.Session.Issuer)
	switch op.Change.Action {
	case SetCompatPasswordAction:
		var fact credentials.CompatFact
		if canonical(op.Change.Payload, &fact) != nil || !fact.Verify() || op.Change.Expected != fact.Request.ExpectedUserRevision {
			return access.ErrInvalid
		}
		return c.AuthorizeCredentialManagement(op.Session, p.Cluster, issuer, op.At, fact.Request.User)
	case DeleteCompatCredentialAction:
		var v access.CompatCredentialDelete
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		if v.User == op.Session.User {
			return c.AuthorizeCredentialManagement(op.Session, p.Cluster, issuer, op.At, v.User)
		}
		if v.Tenant != "" && !c.SystemAllowed(op.Session.User) {
			return c.AuthorizeSession(op.Session, p.Cluster, issuer, op.At, v.Tenant, access.ManageMembers, "")
		}
		return c.AuthorizeSession(op.Session, p.Cluster, issuer, op.At, "", access.ManageCluster, "")
	case AddCompatTokenAction:
		var v access.CompatTokenChange
		if canonical(op.Change.Payload, &v) != nil {
			return access.ErrInvalid
		}
		if v.User == op.Session.User {
			return c.AuthorizeCredentialManagement(op.Session, p.Cluster, issuer, op.At, v.User)
		}
		return c.AuthorizeSession(op.Session, p.Cluster, issuer, op.At, "", access.ManageCluster, "")
	case AddCompatFederationAction, ChangeCompatFederationKeysAction:
		user, err := compatFederationUser(op.Change)
		if err != nil {
			return err
		}
		if user == op.Session.User {
			return c.AuthorizeCredentialManagement(op.Session, p.Cluster, issuer, op.At, user)
		}
		return c.AuthorizeSession(op.Session, p.Cluster, issuer, op.At, "", access.ManageCluster, "")
	}
	return access.ErrInvalid
}

// CompatRegistryAllowed is a compat password's registry rule (purpose
// "registry"): the credential as it is now (access.CompatCredential), its
// scope, ReadOnly, and the account's current roles, as a session of that
// account would be checked (registry permissions), but by account.
//
//   - A tenant registry: the tenant is in its scope (or it has the cluster
//     scope); login and pull need Deploy or ManageRegistry there, push and
//     catalog ManageRegistry (push also the registry-push operation).
//   - The cluster registry: with the cluster scope, a system administrator's
//     rule (ClusterRegistryAllowed); otherwise login and pull need Deploy in
//     one active tenant of its scope.
func (p Policy) CompatRegistryAllowed(c access.Catalog, user, credential string, revision uint64, tenant, node, action string, now int64) error {
	u, v, err := c.CompatCredential(user, credential, revision, "registry", now)
	if err != nil {
		return access.ErrDenied
	}
	if v.ReadOnly && action != "login" && action != "pull" {
		return access.ErrDenied
	}
	allowed := func(t string, a access.Action, node string) bool { return c.Authorize(u.ID, t, a, node) == nil }
	if tenant == "" {
		if v.Cluster {
			admin := c.SystemAllowed(u.ID)
			switch action {
			case "login", "pull", "catalog":
				if admin {
					return nil
				}
			case "push":
				if admin && u.AccountOperationAllowed("registry-push") {
					return nil
				}
			}
			return access.ErrDenied
		}
		if action != "login" && action != "pull" {
			return access.ErrDenied
		}
		for _, t := range v.Tenants {
			if allowed(t, access.Deploy, "") {
				return nil
			}
		}
		return access.ErrDenied
	}
	if !v.Cluster && !slices.Contains(v.Tenants, tenant) {
		return access.ErrDenied
	}
	switch action {
	case "login", "pull":
		if allowed(tenant, access.Deploy, "") || allowed(tenant, access.ManageRegistry, node) {
			return nil
		}
	case "push":
		if u.AccountOperationAllowed("registry-push") && allowed(tenant, access.ManageRegistry, node) {
			return nil
		}
	case "catalog":
		if allowed(tenant, access.ManageRegistry, node) {
			return nil
		}
	}
	return access.ErrDenied
}

// compatFederationUser is the account a federation change is for.
func compatFederationUser(change Change) (string, error) {
	if change.Action == AddCompatFederationAction {
		var v access.CompatFederationChange
		if canonical(change.Payload, &v) != nil {
			return "", access.ErrInvalid
		}
		return v.User, nil
	}
	var v access.CompatFederationKeys
	if canonical(change.Payload, &v) != nil {
		return "", access.ErrInvalid
	}
	return v.User, nil
}
