// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/credentials"
)

// SelfPasswordStage is an account setting its own password (the feature
// account-self-password). Current is the account's current password when it
// has one; without one, Key names an enabled key of the account and Proof is
// that key's signature over access.SelfPasswordProofBytes(cluster, user,
// revision, Credential, Key, Challenge), made in the browser.
type SelfPasswordStage struct {
	Password, Current []byte
	Credential        string
	Key               string
	Challenge, Proof  []byte
}

// Destroy clears the secrets of q.
func (q *SelfPasswordStage) Destroy() {
	clear(q.Password)
	clear(q.Current)
}

// selfPasswordName is the shape of a new password's credential ID
// (PasswordCredential).
var selfPasswordName = regexp.MustCompile(`^password-[0-9]{14}$`)

// ValidSelfPasswordName reports whether id is a credential ID a password gets.
func ValidSelfPasswordName(id string) bool { return selfPasswordName.MatchString(id) }

// HasEnabledPassword reports whether u has an enabled password.
func HasEnabledPassword(u User) bool {
	return slices.ContainsFunc(u.Credentials, func(c Credential) bool { return c.Enabled && c.Method == MethodPassword })
}

// PublicHasEnabledPassword is HasEnabledPassword for the public view.
func PublicHasEnabledPassword(u PublicUser) bool {
	return slices.ContainsFunc(u.Credentials, func(c access.PublicCredential) bool { return c.Enabled && c.Method == MethodPassword })
}

func (c *realConn) StageSelfPassword(ctx context.Context, q SelfPasswordStage) (StagedPassword, error) {
	const m = "initial-credential-stage"
	u, err := c.OwnCredentials(ctx)
	if err != nil {
		return StagedPassword{}, err
	}
	s, done, err := c.open(ctx, m, true)
	if err != nil {
		return StagedPassword{}, err
	}
	defer done()
	// The builtin store, on the voter that issued the session.
	c.mu.Lock()
	owner := c.selected
	c.mu.Unlock()
	if [32]byte(owner.Key) != s.Issuer {
		owner = c.peer
	}
	r := credentials.InitialRequest{Schema: 1, Cluster: c.c.Cluster, Owner: [32]byte(owner.Key), User: u.ID, Username: u.Username, Credential: q.Credential, Profile: credentials.BuiltinProfile, Method: access.Password, ExpectedUserRevision: u.Revision, At: time.Now().Unix(), Self: true, Key: q.Key, Challenge: q.Challenge, Proof: q.Proof}
	if _, err = rand.Read(r.Operation[:]); err != nil || !r.Valid() || !ValidSelfPasswordName(q.Credential) {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	reply, err := c.c.StageSelfPassword(ctx, owner, s, r, q.Password, q.Current)
	clear(reply.Token)
	if err != nil {
		return StagedPassword{}, realError(m, err)
	}
	return StagedPassword{Fact: reply.Fact, Expected: r.ExpectedUserRevision}, nil
}

func (c *realConn) StageReplacePassword(ctx context.Context, username string, password []byte) (StagedPassword, error) {
	const m = "initial-credential-stage"
	u, err := c.UserCredentials(ctx, username)
	if err != nil {
		return StagedPassword{}, err
	}
	s, done, err := c.open(ctx, m, true)
	if err != nil {
		return StagedPassword{}, err
	}
	defer done()
	profile, err := c.c.InitialCredentialProfile(ctx, c.peer, s)
	if err != nil {
		return StagedPassword{}, realError(m, err)
	}
	r := credentials.InitialRequest{Schema: 1, Cluster: c.c.Cluster, Owner: [32]byte(c.peer.Key), User: u.ID, Username: u.Username, Credential: PasswordCredential(time.Now()), Profile: profile, Method: access.Password, ExpectedUserRevision: u.Revision, At: time.Now().Unix(), Replace: HasEnabledPassword(u)}
	if _, err = rand.Read(r.Operation[:]); err != nil || !r.Valid() {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	reply, err := c.c.StageInitialCredential(ctx, c.peer, s, r, password)
	clear(reply.Token)
	if err != nil {
		return StagedPassword{}, realError(m, err)
	}
	return StagedPassword{Fact: reply.Fact, Expected: r.ExpectedUserRevision}, nil
}

// --- fake ---

func (c *fakeConn) StageSelfPassword(ctx context.Context, q SelfPasswordStage) (StagedPassword, error) {
	const m = "initial-credential-stage"
	actor, err := c.lockSession(ctx, m)
	if err != nil {
		return StagedPassword{}, err
	}
	defer c.unlock()
	w := c.f.w
	u := w.users[actor]
	if !access.ValidSelfPassword(q.Password) || !ValidSelfPasswordName(q.Credential) {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	if HasEnabledPassword(u.rec) {
		if u.secret == "" || string(q.Current) != u.secret {
			return StagedPassword{}, fail(m, CodeDenied, "")
		}
	} else if q.Key == "" || len(q.Challenge) != 32 || len(q.Proof) != 64 {
		return StagedPassword{}, fail(m, CodeDenied, "")
	}
	r := credentials.InitialRequest{Schema: 1, Cluster: w.cluster, Owner: pub32(w.issuer), User: u.rec.ID, Username: u.rec.Username, Credential: q.Credential, Profile: "builtin", Method: access.Password, ExpectedUserRevision: u.rec.Revision, At: c.f.now().Unix(), Self: true, Key: q.Key, Challenge: q.Challenge, Proof: q.Proof}
	_, _ = rand.Read(r.Operation[:])
	fact, err := credentials.SignInitialFactChecked(r, w.issuer, HasEnabledPassword(u.rec))
	if err != nil {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	if w.invites == nil {
		w.invites = map[string]fakeInvite{}
	}
	w.invites[hex.EncodeToString(r.Operation[:])] = fakeInvite{user: u.rec.ID, credential: r.Credential, token: string(q.Password), password: true}
	return StagedPassword{Fact: fact, Expected: r.ExpectedUserRevision}, nil
}

func (c *fakeConn) StageReplacePassword(ctx context.Context, username string, password []byte) (StagedPassword, error) {
	const m = "initial-credential-stage"
	actor, err := c.lockSession(ctx, m)
	if err != nil {
		return StagedPassword{}, err
	}
	defer c.unlock()
	w := c.f.w
	if !w.admin(actor) {
		return StagedPassword{}, fail(m, CodeDenied, "")
	}
	u := w.byName(username)
	if u == nil {
		return StagedPassword{}, fail(m, CodeMissing, "")
	}
	if !access.ValidSelfPassword(password) {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	r := credentials.InitialRequest{Schema: 1, Cluster: w.cluster, Owner: pub32(w.issuer), User: u.rec.ID, Username: u.rec.Username, Credential: PasswordCredential(c.f.now()), Profile: "builtin", Method: access.Password, ExpectedUserRevision: u.rec.Revision, At: c.f.now().Unix(), Replace: HasEnabledPassword(u.rec)}
	_, _ = rand.Read(r.Operation[:])
	fact, err := credentials.SignInitialFact(r, w.issuer)
	if err != nil {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	if w.invites == nil {
		w.invites = map[string]fakeInvite{}
	}
	w.invites[hex.EncodeToString(r.Operation[:])] = fakeInvite{user: u.rec.ID, credential: r.Credential, token: string(password), password: true, admin: true}
	return StagedPassword{Fact: fact, Expected: r.ExpectedUserRevision}, nil
}
