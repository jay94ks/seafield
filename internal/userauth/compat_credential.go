// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Compat passwords (external-compat contract (2)): the account sends its
// new compat password to one voter, on the pinned connection only, like an
// initial password (handleInitialCredential). The voter seals the verifier
// in the builtin store and signs a fact; the account then signs
// set-compat-password with it.
var (
	_ = defineOwnPath(api.CompatPasswordStageMethod)
	_ = defineOwnPath(api.CompatPasswordObserveMethod)
)

// CodeCompatSameAsAccount: the compat password is the account password.
const CodeCompatSameAsAccount = "compat-same-as-account"

func (r Request) compatPasswordRequest() bool {
	return r.Method == api.CompatPasswordStageMethod.Name || r.Method == api.CompatPasswordObserveMethod.Name
}

func (s Service) handleCompatPassword(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, envelope Envelope, request Request, binding userBinding) error {
	denied := Reply{Schema: 1, Code: "denied"}
	stage := request.Method == api.CompatPasswordStageMethod.Name
	q, ok := paramsOf(request, api.CompatPasswordStageMethod)
	if !stage {
		var o api.CompatPasswordObserveQuery
		o, ok = paramsOf(request, api.CompatPasswordObserveMethod)
		q = api.CompatPasswordQuery{Request: o.Request}
	}
	defer clear(q.Secret)
	if !ok || frame.Kind != 1 || envelope.Relay != nil || envelope.Session == nil || s.Credentials == nil || s.Self == nil {
		return s.respond(stream, frame, digest, denied)
	}
	r := q.Request
	session := *envelope.Session
	if r.Owner != s.Self.Public || session.Key != binding.key || access.VerifyRequest(session, binding.challenge, envelope.Body, envelope.Signature) != nil {
		return s.respond(stream, frame, digest, denied)
	}
	allowed := func() (access.User, string) {
		view, err := s.authenticationView(ctx)
		if err != nil {
			return access.User{}, "unavailable"
		}
		if s.Enabled != nil && !s.Enabled(view.State) || s.Policy.CompatPasswordAllowed(view.State, session, time.Now().Unix(), r) != nil {
			return access.User{}, "denied"
		}
		catalog, err := s.Policy.Catalog(view.State)
		if err != nil {
			return access.User{}, "unavailable"
		}
		u, _ := catalog.User(r.User)
		return u, ""
	}
	account, code := allowed()
	if code != "" {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: code})
	}
	if !s.Credentials.Ready(r.Reference()) {
		// Nothing was sent: this node is not a ready voter.
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	var err error
	if stage {
		source, sourceErr := conn.CredentialSource()
		if sourceErr != nil {
			return s.respond(stream, frame, digest, denied)
		}
		err = s.Credentials.PrepareCompat(ctx, r, account, q.Secret, source, time.Now())
	} else {
		err = s.Credentials.ObserveCompat(ctx, r)
	}
	switch {
	case errors.Is(err, credentials.ErrSameAsAccount):
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: CodeCompatSameAsAccount})
	case errors.Is(err, credentials.ErrThrottled):
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "throttled"})
	case err != nil:
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "credential-write-unknown"})
	}
	// The write may overlap account changes; the entry does its own CAS.
	if _, code = allowed(); code != "" {
		if code == "denied" {
			code = "conflict"
		}
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: code})
	}
	fact, err := credentials.SignCompatFact(r, s.Self.Private)
	if err != nil {
		return s.respond(stream, frame, digest, denied)
	}
	return s.respond(stream, frame, digest, sessionlessReply(api.CompatPasswordReply{Fact: fact}))
}

// StageCompatPassword sends one compat password to voter owner. The caller
// persists the PUBLIC request first; after an uncertain error it uses
// ObserveCompatPassword, never Stage again with the same request.
func (c Client) StageCompatPassword(ctx context.Context, owner sfcp.Peer, session access.Session, request credentials.CompatRequest, password []byte) (credentials.CompatFact, error) {
	if !credentials.ValidCompatPassword(password) {
		return credentials.CompatFact{}, sfcp.ErrAdmission
	}
	return c.compatPasswordExchange(ctx, owner, session, request, password)
}

func (c Client) ObserveCompatPassword(ctx context.Context, owner sfcp.Peer, session access.Session, request credentials.CompatRequest) (credentials.CompatFact, error) {
	return c.compatPasswordExchange(ctx, owner, session, request, nil)
}

func (c Client) compatPasswordExchange(ctx context.Context, owner sfcp.Peer, session access.Session, request credentials.CompatRequest, password []byte) (credentials.CompatFact, error) {
	if c.Verify(session) != nil || !request.Valid() || request.Cluster != c.Cluster || request.Owner != [32]byte(owner.Key) || request.User != session.User {
		return credentials.CompatFact{}, sfcp.ErrAdmission
	}
	var reply Reply
	var err error
	if password == nil {
		reply, err = ownerExchange(ctx, c, owner, session, api.CompatPasswordObserveMethod, api.CompatPasswordObserveQuery{Request: request})
	} else {
		reply, err = ownerExchange(ctx, c, owner, session, api.CompatPasswordStageMethod, api.CompatPasswordQuery{Request: request, Secret: password})
	}
	if err != nil {
		return credentials.CompatFact{}, err
	}
	defer clear(reply.Data)
	out, ok := replyData[api.CompatPasswordReply](reply)
	if !ok || !out.Fact.Verify() || !out.Fact.Request.Equal(request) {
		return credentials.CompatFact{}, sfcp.ErrFrame
	}
	return out.Fact, nil
}
