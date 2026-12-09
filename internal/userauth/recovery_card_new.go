// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/recoverycard"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The cells leave only on this connection to a voter, never a relay.
var _ = defineOwnPath(api.RecoveryCardNewMethod)

// recoveryCardNew makes and seals user's first card on this voter and
// returns its line and cells once. Nothing is written to Raft here: the
// card goes in with the account's first key or password, and a sealed
// record nothing commits is pruned by the builtin retention.
func (s Service) recoveryCardNew(ctx context.Context, stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, envelope Envelope, request Request, binding userBinding) error {
	denied := Reply{Schema: 1, Code: "denied"}
	q, ok := paramsOf(request, api.RecoveryCardNewMethod)
	if !ok || frame.Kind != 1 || envelope.Relay != nil || envelope.Session == nil || s.Credentials == nil || s.Self == nil {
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
	p, err := s.Policy.Current(view.State)
	if err != nil {
		return s.respond(stream, frame, digest, denied)
	}
	members, err := p.Members(view.State)
	if err != nil {
		return s.respond(stream, frame, digest, denied)
	}
	if !slices.Contains(members.SessionIssuers(), s.Self.Public) {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "not-session-issuer"})
	}
	c, err := p.Catalog(view.State)
	if err != nil || s.Enabled != nil && !s.Enabled(view.State) {
		return s.respond(stream, frame, digest, denied)
	}
	if !c.RecoveryCards() {
		if !s.recoveryCardsAvailable() {
			return s.respond(stream, frame, digest, denied)
		}
		// The switch the commit will make: accounts with a key are marked.
		c = c.WithCredentialRevisions().WithRecoveryCards()
	}
	now := time.Now()
	issuer := p.Issuer(session.Issuer)
	var authorized error
	if session.User == q.User {
		authorized = c.AuthorizeCredentialManagement(session, p.Cluster, issuer, now.Unix(), q.User)
	} else {
		authorized = c.AuthorizeSession(session, p.Cluster, issuer, now.Unix(), "", access.ManageCluster, "")
	}
	if authorized != nil || access.IsRecoverySession(session) || c.FirstCardAllowed(session.User, q.User) != nil {
		return s.respond(stream, frame, digest, denied)
	}
	if !s.Credentials.RecoveryWrite(now) {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	card, err := recoverycard.New(rand.Reader)
	if err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	defer card.Destroy()
	var id [6]byte
	if _, err = rand.Read(id[:]); err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	credential := "card-" + hex.EncodeToString(id[:])
	ref, err := s.Credentials.SealRecoveryCard(ctx, p.Cluster, q.User, credential, card, now)
	if err != nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	out := api.RecoveryCardNewReply{
		Credential: access.Credential{ID: credential, Method: access.RecoveryCard, VerifierRef: ref, Enabled: true, Recovery: &access.RecoveryState{Serial: card.Serial, IssuedAt: now.Unix()}},
		Card:       api.RecoveryCardSheet{Serial: card.Serial, IssuedAt: now.Unix(), Values: card.Values},
	}
	reply := sessionlessReply(out)
	defer clear(reply.Data)
	return s.respond(stream, frame, digest, reply)
}

// RecoveryCardNew asks voter (a session issuer, reached directly) for
// user's first card. Write the sheet to the card file before committing
// the credential; the cells are never shown again.
func (c Client) RecoveryCardNew(ctx context.Context, voter sfcp.Peer, session access.Session, user string) (api.RecoveryCardNewReply, error) {
	reply, err := ownerExchange(ctx, c, voter, session, api.RecoveryCardNewMethod, api.RecoveryCardNewQuery{User: user})
	if err != nil {
		return api.RecoveryCardNewReply{}, err
	}
	defer clear(reply.Data)
	out, ok := replyData[api.RecoveryCardNewReply](reply)
	if !ok {
		if reply.Code == "" || reply.Code == "ok" {
			return api.RecoveryCardNewReply{}, sfcp.ErrFrame
		}
		return api.RecoveryCardNewReply{}, &Error{Code: reply.Code}
	}
	if out.Credential.Method != access.RecoveryCard || out.Credential.Recovery == nil || out.Credential.Recovery.Serial != out.Card.Serial {
		return api.RecoveryCardNewReply{}, sfcp.ErrFrame
	}
	return out, nil
}
