// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// These run with a session, but only on the pinned owner connection, never
// a relay (handleInitialCredential).
var (
	_ = defineOwnPath(api.InitialCredentialProfileMethod)
	_ = defineOwnPath(api.InitialCredentialStageMethod)
	_ = defineOwnPath(api.InitialCredentialObserveMethod)
)

func (r Request) initialCredentialRequest() bool {
	return r.Method == api.InitialCredentialStageMethod.Name || r.Method == api.InitialCredentialObserveMethod.Name || r.Method == api.InitialCredentialProfileMethod.Name
}

// Private input stays on the explicitly pinned owner connection. The normal
// follower relay never sees a password, generated token, or provider material.
func (s Service) handleInitialCredential(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, envelope Envelope, request Request, binding userBinding) error {
	denied := Reply{Schema: 1, Code: "denied"}
	if request.Method == api.InitialCredentialProfileMethod.Name {
		return s.initialCredentialProfile(ctx, stream, frame, digest, envelope, binding)
	}
	stage := request.Method == api.InitialCredentialStageMethod.Name
	q, ok := paramsOf(request, api.InitialCredentialStageMethod)
	if !stage {
		var o api.InitialCredentialObserveQuery
		o, ok = paramsOf(request, api.InitialCredentialObserveMethod)
		q = api.InitialCredentialQuery{Request: o.Request}
	}
	defer clear(q.Secret)
	defer clear(q.Current)
	if !ok || frame.Kind != 1 || envelope.Relay != nil || envelope.Session == nil || s.Credentials == nil || s.Self == nil {
		return s.respond(stream, frame, digest, denied)
	}
	r := q.Request
	session := *envelope.Session
	if r.Owner != s.Self.Public || session.Key != binding.key || access.VerifyRequest(session, binding.challenge, envelope.Body, envelope.Signature) != nil {
		return s.respond(stream, frame, digest, denied)
	}
	view, err := s.authenticationView(ctx)
	if err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	if s.Enabled != nil && !s.Enabled(view.State) || s.Policy.InitialCredentialAllowed(view.State, session, time.Now().Unix(), r) != nil {
		return s.respond(stream, frame, digest, denied)
	}
	if !s.Credentials.Ready(r.Reference()) {
		// Nothing was sent to a provider: a builtin owner that is not a
		// ready voter, or a profile this node does not have.
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	var issued credentials.InitialIssued
	defer issued.Destroy()
	source := ""
	if stage {
		var sourceErr error
		if source, sourceErr = conn.CredentialSource(); sourceErr != nil {
			return s.respond(stream, frame, digest, denied)
		}
	}
	checked := false
	if r.Self {
		// The account's own password: with an enabled one the owner checks
		// the current password (a refusal looks like a refused login and
		// the input is never logged); without one the request must carry a
		// valid key proof.
		account, hasPassword, proofOK, selfErr := s.Policy.SelfPasswordState(view.State, r)
		switch {
		case selfErr != nil:
			logsub.Debugf(logsub.Vault, "self password stage refused: account %q not readable: %v", r.User, selfErr)
			return s.respond(stream, frame, digest, denied)
		case hasPassword:
			if stage && s.Credentials.CheckCurrentPassword(ctx, r.Cluster, account, q.Current, source, time.Now()) != nil {
				logsub.Debugf(logsub.Vault, "self password stage refused: the current password check failed for account %q", r.User)
				return s.respond(stream, frame, digest, denied)
			}
			checked = true
		case !proofOK:
			logsub.Debugf(logsub.Vault, "self password stage refused: account %q has no password and the key proof does not verify", r.User)
			return s.respond(stream, frame, digest, denied)
		}
	}
	if stage {
		issued, err = s.Credentials.PrepareInitial(ctx, r, q.Secret, source, time.Now())
	} else {
		err = s.Credentials.ObserveInitial(ctx, r)
	}
	if err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "credential-write-unknown"})
	}
	// Provider work may overlap role/user/owner changes. Publication needs a
	// fresh quorum view and still performs its own exact target-user CAS.
	view, err = s.authenticationView(ctx)
	if err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	if s.Enabled != nil && !s.Enabled(view.State) || s.Policy.InitialCredentialAllowed(view.State, session, time.Now().Unix(), r) != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "conflict"})
	}
	fact, err := credentials.SignInitialFactChecked(r, s.Self.Private, checked)
	if err != nil {
		return s.respond(stream, frame, digest, denied)
	}
	out := api.InitialCredentialReply{Fact: fact}
	if stage {
		out.Token = issued.Token
	}
	reply := sessionlessReply(out)
	defer clear(reply.Data)
	return s.respond(stream, frame, digest, reply)
}

// initialCredentialProfile names this server's default provider to a
// system administrator who may issue initial credentials.
func (s Service) initialCredentialProfile(ctx context.Context, stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, envelope Envelope, binding userBinding) error {
	denied := Reply{Schema: 1, Code: "denied"}
	if frame.Kind != 1 || envelope.Relay != nil || envelope.Session == nil || s.Credentials == nil || s.Self == nil {
		return s.respond(stream, frame, digest, denied)
	}
	session := *envelope.Session
	if session.Key != binding.key || access.VerifyRequest(session, binding.challenge, envelope.Body, envelope.Signature) != nil {
		return s.respond(stream, frame, digest, denied)
	}
	view, err := s.authenticationView(ctx)
	if err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	if s.Enabled != nil && !s.Enabled(view.State) || s.Policy.InitialCredentialProfileAllowed(view.State, session, time.Now().Unix()) != nil {
		return s.respond(stream, frame, digest, denied)
	}
	return s.respond(stream, frame, digest, sessionlessReply(api.InitialCredentialProfileReply{Profile: s.Credentials.DefaultProfile()}))
}

// ownerExchange sends a session request for m with Params p to owner only:
// no redirect, so private input never reaches another server.
func ownerExchange[P, R any](ctx context.Context, c Client, owner sfcp.Peer, session access.Session, m api.Method[P, R], p P) (Reply, error) {
	body, err := sessionlessRequest(m, p)
	if err != nil {
		return Reply{}, err
	}
	defer clear(body)
	reply, _, err := c.exchange(ctx, owner, func(conn *sfcp.Session) (Envelope, error) {
		return Envelope{Body: body, Session: &session, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(session, conn.PeerChallenge(), body))}, nil
	}, false)
	return reply, err
}

// InitialCredentialProfile asks owner which provider it uses by default.
func (c Client) InitialCredentialProfile(ctx context.Context, owner sfcp.Peer, session access.Session) (string, error) {
	if c.Verify(session) != nil {
		return "", sfcp.ErrAdmission
	}
	reply, err := ownerExchange(ctx, c, owner, session, api.InitialCredentialProfileMethod, api.NoParams{})
	if err != nil {
		return "", err
	}
	out, ok := replyData[api.InitialCredentialProfileReply](reply)
	if !ok || out.Profile == "" {
		return "", sfcp.ErrFrame
	}
	return out.Profile, nil
}

// StageInitialCredential is one explicit dispatch. The caller first persists
// PUBLIC InitialRequest; after any uncertain error it uses Observe, never
// repeats Stage. A returned token must remain in memory until the separately
// signed issue-initial-credential action succeeds, then be shown once/cleared.
func (c Client) StageInitialCredential(ctx context.Context, owner sfcp.Peer, session access.Session, request credentials.InitialRequest, password []byte) (api.InitialCredentialReply, error) {
	return c.initialCredentialExchange(ctx, owner, session, request, password, nil, false)
}

// StageSelfPassword is StageInitialCredential for a Self request whose
// account has a password: current is that password, which the owner checks
// before it writes password. current is cleared by the caller.
func (c Client) StageSelfPassword(ctx context.Context, owner sfcp.Peer, session access.Session, request credentials.InitialRequest, password, current []byte) (api.InitialCredentialReply, error) {
	if !request.Self {
		return api.InitialCredentialReply{}, sfcp.ErrAdmission
	}
	return c.initialCredentialExchange(ctx, owner, session, request, password, current, false)
}
func (c Client) ObserveInitialCredential(ctx context.Context, owner sfcp.Peer, session access.Session, request credentials.InitialRequest) (api.InitialCredentialReply, error) {
	return c.initialCredentialExchange(ctx, owner, session, request, nil, nil, true)
}
func (c Client) initialCredentialExchange(ctx context.Context, owner sfcp.Peer, session access.Session, request credentials.InitialRequest, password, current []byte, observe bool) (api.InitialCredentialReply, error) {
	if c.Verify(session) != nil || !request.Valid() || request.Cluster != c.Cluster || request.Owner != [32]byte(owner.Key) || observe && password != nil {
		return api.InitialCredentialReply{}, sfcp.ErrAdmission
	}
	if !observe && (request.Method == access.Password && (len(password) == 0 || len(password) > 1024) || request.Method == access.Token && len(password) != 0) {
		return api.InitialCredentialReply{}, sfcp.ErrAdmission
	}
	var reply Reply
	var err error
	if observe {
		reply, err = ownerExchange(ctx, c, owner, session, api.InitialCredentialObserveMethod, api.InitialCredentialObserveQuery{Request: request})
	} else {
		reply, err = ownerExchange(ctx, c, owner, session, api.InitialCredentialStageMethod, api.InitialCredentialQuery{Request: request, Secret: password, Current: current})
	}
	defer clear(reply.Data)
	if err != nil {
		return api.InitialCredentialReply{}, err
	}
	out, ok := replyData[api.InitialCredentialReply](reply)
	if !ok || !out.Fact.Verify() || !out.Fact.Request.Equal(request) || observe && len(out.Token) != 0 || request.Method == access.Password && len(out.Token) != 0 || request.Method == access.Token && !observe && len(out.Token) != 43 {
		clear(out.Token)
		return api.InitialCredentialReply{}, sfcp.ErrFrame
	}
	return out, nil
}
