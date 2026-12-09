// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/loginlog"
)

// The methods a client sends before it has a session (R09 2c). Their
// requests and replies are typed like every other method, but serve answers
// them on their own paths: server-version without a catalog, the logins
// with the connection's binding and, for a private-key login on a member
// that issues no sessions, a relay to the leader (forwardLogin).

// ChallengeQuery asks for a private-key login ticket for Username's key
// UserKey.
// Lifetime, when set, is the session length in seconds the login asks for
// (access.SessionLifetime cuts it); a client sends it only while the
// cluster has account-session-renew-v1.
type ChallengeQuery struct {
	Username string
	UserKey  [32]byte
	Lifetime int64 `json:",omitempty"`
}

func (q ChallengeQuery) Valid() bool {
	return q.Username != "" && q.UserKey != ([32]byte{}) && q.Lifetime >= 0
}

// KeyLoginQuery sends a ticket's signed key proof.
type KeyLoginQuery struct {
	Ticket      Ticket
	Proof       access.KeyProof
	LoginClient *loginlog.Client `json:",omitempty"`
}

func (q KeyLoginQuery) Valid() bool { return q.LoginClient == nil || q.LoginClient.Valid() }

// CredentialChallengeQuery asks for a password or token login ticket.
// Credential, when set, names one credential of that method; Lifetime is
// as in ChallengeQuery.
type CredentialChallengeQuery struct {
	Username   string
	AuthMethod access.Method
	Credential string `json:",omitempty"`
	Lifetime   int64  `json:",omitempty"`
}

func (q CredentialChallengeQuery) Valid() bool {
	return q.Username != "" && (q.AuthMethod == access.Password || q.AuthMethod == access.Token) && q.Lifetime >= 0
}

// CredentialLoginQuery sends the secret for a credential ticket. The
// request is signed with the session key over its body (credentialLoginBytes).
type CredentialLoginQuery struct {
	Ticket      Ticket
	Secret      []byte
	LoginClient *loginlog.Client `json:",omitempty"`
}

func (q CredentialLoginQuery) Valid() bool {
	return len(q.Secret) > 0 && len(q.Secret) <= 1024 && (q.Ticket.AuthMethod == access.Password || q.Ticket.AuthMethod == access.Token) && (q.LoginClient == nil || q.LoginClient.Valid())
}

var ServerVersionMethod = Method[NoParams, ServerVersion]{Name: "server-version"}

var ChallengeMethod = Method[ChallengeQuery, Ticket]{Name: "challenge"}

var LoginMethod = Method[KeyLoginQuery, access.Session]{Name: "login"}

var CredentialChallengeMethod = Method[CredentialChallengeQuery, Ticket]{Name: "credential-challenge"}

var CredentialLoginMethod = Method[CredentialLoginQuery, access.Session]{Name: "credential-login"}

// SessionRenewQuery asks for a new session in place of the request's own
// password or token session. It is signed with
// that session's key; Lifetime is as in ChallengeQuery.
type SessionRenewQuery struct {
	Lifetime int64 `json:",omitempty"`
}

func (q SessionRenewQuery) Valid() bool { return q.Lifetime >= 0 }

// SessionRenewMethod renews a live password or token session: the same
// user, credential and session key, checked against the current catalog,
// and never past access.RenewLimit. An ended session needs a new login.
var SessionRenewMethod = Method[SessionRenewQuery, access.Session]{Name: "session-renew"}
