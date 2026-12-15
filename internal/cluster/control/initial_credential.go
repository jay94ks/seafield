// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/logsub"
)

// InitialCredentialAllowed is reused before private provider effects and at
// public activation. Stage/observe is not a substitute for the final user CAS.
func (p Policy) InitialCredentialAllowed(s state.State, session access.Session, at int64, request credentials.InitialRequest) error {
	p, err := p.Current(s)
	if err != nil || !request.Valid() || request.Cluster != p.Cluster || request.At > at || request.Method == access.Token && at >= request.ExpiresAt() {
		return access.ErrDenied
	}
	users, err := p.Catalog(s)
	if err != nil {
		return err
	}
	recovery := access.IsRecoverySession(session)
	if recovery {
		// A card's recovery session sets its own account's new password.
		if users.AuthorizeCredentialManagement(session, p.Cluster, p.Issuer(session.Issuer), at, request.User) != nil || request.Method != access.Password || request.NewForm() {
			logsub.Debugf(logsub.Vault, "initial credential refused: a recovery session sets its own first password only (method %s, new form %v)", request.Method, request.NewForm())
			return access.ErrDenied
		}
	} else if request.Self {
		// The account itself: a full login session of its own, with the
		// credential-management ceiling. Its proof is checked by the owner
		// at stage and again by the reducer.
		if !users.SelfPasswordSession(session, request.User) || users.AuthorizeCredentialManagement(session, p.Cluster, p.Issuer(session.Issuer), at, request.User) != nil {
			logsub.Debugf(logsub.Vault, "self password refused: session of %q credential %q is not a full login of account %q with credential management", session.User, session.Credential, request.User)
			return access.ErrDenied
		}
	} else if users.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, "", access.ManageCluster, "") != nil || users.OperationAllowed(session, "issue-initial-credential") != nil {
		return access.ErrDenied
	}
	members, err := p.Members(s)
	if err != nil || !members.WorkKey(request.Owner) || request.Profile == credentials.BuiltinProfile && !members.VoterKey(request.Owner) {
		return access.ErrDenied
	}
	u, ok := users.User(request.User)
	if !ok || u.Username != request.Username || u.Revision != request.ExpectedUserRevision {
		return access.ErrConflict
	}
	switch {
	case recovery:
		_, err = users.InstallRecoveredPassword(u.ID, u.Revision, request.CredentialRecord())
	case request.Self:
		// The owner's password check happens at stage and in the fact; a key
		// proof is checked here as well as at install.
		_, err = users.InstallSelfPassword(u.ID, u.Revision, request.CredentialRecord(), true, selfProof(p.Cluster, users, request))
	case request.Replace:
		_, err = users.ReplacePassword(session.User, u.ID, u.Revision, request.CredentialRecord())
	default:
		_, err = users.InstallInitialCredential(session.User, u.ID, u.Revision, request.CredentialRecord(), nil)
	}
	return err
}

// InitialCredentialProfileAllowed admits asking a server for its default
// credential provider: the same authority that issues initial credentials.
func (p Policy) InitialCredentialProfileAllowed(s state.State, session access.Session, at int64) error {
	p, err := p.Current(s)
	if err != nil {
		return access.ErrDenied
	}
	users, err := p.Catalog(s)
	if err != nil {
		return err
	}
	if users.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, "", access.ManageCluster, "") != nil || users.OperationAllowed(session, "issue-initial-credential") != nil {
		return access.ErrDenied
	}
	return nil
}

func (p Policy) installInitialCredential(s state.State, c access.Catalog, change Change, recovery, selfPassword bool) (access.Catalog, error) {
	var fact credentials.InitialFact
	if canonical(change.Payload, &fact) != nil || !fact.Verify() || fact.Request.Cluster != p.Cluster || fact.Request.ExpectedUserRevision != change.Expected {
		return c, access.ErrInvalid
	}
	if fact.Request.NewForm() && !selfPassword {
		// Without the feature the entry keeps the verdict older builds give it: they cannot decode the new request fields.
		logsub.Debugf(logsub.Vault, "issue-initial-credential refused: a replacing or self password needs the self-password feature on the entry")
		return c, access.ErrInvalid
	}
	members, err := p.Members(s)
	if err != nil || !members.WorkKey(fact.Request.Owner) {
		return c, access.ErrDenied
	}
	if !p.builtinInitialRecord(s, fact.Request) {
		return c, access.ErrConflict
	}
	u, known := c.User(fact.Request.User)
	if !known || u.Username != fact.Request.Username {
		return c, access.ErrConflict
	}
	if recovery {
		if change.Principal != u.ID {
			return c, access.ErrDenied
		}
		if fact.Request.NewForm() || fact.RecoveryCard != nil || c.RecoveryAdditionAllowed(u.ID, access.Password) != nil {
			return c, access.ErrDenied // the session came from a card; one password
		}
		return c.InstallRecoveredPassword(u.ID, change.Expected, fact.Request.CredentialRecord())
	}
	if fact.Request.NewForm() {
		if fact.RecoveryCard != nil {
			logsub.Debugf(logsub.Vault, "issue-initial-credential refused: a replacing or self password carries no recovery card")
			return c, access.ErrDenied
		}
		if fact.Request.Self {
			if change.Principal != u.ID {
				logsub.Debugf(logsub.Vault, "self password refused: actor %q is not account %q", change.Principal, u.ID)
				return c, access.ErrDenied
			}
			return c.InstallSelfPassword(u.ID, change.Expected, fact.Request.CredentialRecord(), fact.Checked, selfProof(p.Cluster, c, fact.Request))
		}
		return c.ReplacePassword(change.Principal, u.ID, change.Expected, fact.Request.CredentialRecord())
	}
	return c.InstallInitialCredential(change.Principal, u.ID, change.Expected, fact.Request.CredentialRecord(), fact.RecoveryCard)
}

// selfProof is the key proof of a Self request, checked against the catalog's
// enabled keys at the request's expected account revision.
func selfProof(cluster [32]byte, c access.Catalog, r credentials.InitialRequest) func() bool {
	if r.Key == "" {
		return nil
	}
	return func() bool {
		ok := c.VerifySelfPasswordProof(cluster, r.User, r.ExpectedUserRevision, r.Credential, r.Key, r.Challenge, r.Proof)
		if !ok {
			logsub.Debugf(logsub.Vault, "self password refused: the proof does not verify against an enabled key %q of account %q at revision %d", r.Key, r.User, r.ExpectedUserRevision)
		}
		return ok
	}
}

// SelfPasswordState is what the owner needs to stage a Self request: the
// account's record, whether it has an enabled password (then the owner checks
// the current one), and whether the request's key proof verifies (needed when
// it has none).
func (p Policy) SelfPasswordState(s state.State, request credentials.InitialRequest) (account access.User, hasPassword, proofOK bool, err error) {
	p, err = p.Current(s)
	if err != nil {
		return access.User{}, false, false, err
	}
	users, err := p.Catalog(s)
	if err != nil {
		return access.User{}, false, false, err
	}
	u, ok := users.User(request.User)
	if !ok || !request.Self {
		return access.User{}, false, false, access.ErrDenied
	}
	if users.HasEnabledPassword(u.ID) {
		return u, true, false, nil
	}
	return u, false, selfProof(p.Cluster, users, request) != nil && selfProof(p.Cluster, users, request)(), nil
}
