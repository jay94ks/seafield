// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/recoverycard"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Recovery with a recovery card: recovery-challenge, then recovery-answer
// on the same connection (devel/design/credential-recovery-cards.md).
// Every refusal before an answer is counted is the same "denied", so the
// entrance does not tell whether an account or card exists.

func recoveryTicketBytes(t api.RecoveryTicket) []byte {
	t.Signature = nil
	raw, _ := json.Marshal(t)
	return append([]byte("sfc-user-recovery-ticket-1\x00"), raw...)
}

func recoveryAnswerBytes(cluster, key, challenge [32]byte, body []byte) []byte {
	b := append([]byte("sfc-user-recovery-answer-1\x00"), cluster[:]...)
	b = append(b, key[:]...)
	b = append(b, challenge[:]...)
	digest := sha256.Sum256(body)
	return append(b, digest[:]...)
}

func recoveryScopes() []access.Scope {
	return []access.Scope{{Tenant: "*", Actions: []access.Action{access.Recover}}}
}

// recoverableCard is user's card if it may be answered now.
func recoverableCard(c access.Catalog, u access.User) (access.Credential, bool) {
	if !c.RecoveryCards() || !u.Enabled || u.AutomationOnly {
		return access.Credential{}, false
	}
	for _, v := range u.Credentials {
		if v.Method == access.RecoveryCard {
			return v, v.Enabled && v.Recovery != nil && !v.Recovery.Locked
		}
	}
	return access.Credential{}, false
}

func (s Service) recoveryChallenge(ctx context.Context, c access.Catalog, binding userBinding, q api.RecoveryChallengeQuery, remote string) Reply {
	denied := Reply{Schema: 1, Code: "denied"}
	u, ok := c.Username(q.Username)
	if !ok {
		return denied
	}
	card, ok := recoverableCard(c, u)
	if !ok {
		return denied
	}
	if !s.Credentials.Ready(card.VerifierRef) {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	now := time.Now()
	opened, err := s.Credentials.RecoveryCard(ctx, s.Policy.Cluster, u, card, remote, now)
	if err != nil {
		return denied
	}
	question := recoverycard.Positions(opened.QuestionKey, card.ID)
	opened.Destroy()
	t := api.RecoveryTicket{Schema: 1, Cluster: s.Policy.Cluster, User: u.ID, Username: u.Username, Card: card.ID, CardRevision: card.Revision, Question: question, SessionKey: binding.key, Challenge: binding.challenge, Issuer: s.Self.Public, IssuedAt: now.Unix(), Deadline: now.Unix() + 300}
	if _, err = rand.Read(t.Nonce[:]); err != nil {
		return denied
	}
	t.Signature = ed25519.Sign(s.Self.Private, recoveryTicketBytes(t))
	return sessionlessReply(t)
}

func (s Service) recoveryAnswer(ctx context.Context, c access.Catalog, binding userBinding, q api.RecoveryAnswerQuery, envelope Envelope, remote string) Reply {
	denied := Reply{Schema: 1, Code: "denied"}
	now := time.Now()
	t := q.Ticket
	if !ed25519.Verify(ed25519.PublicKey(binding.key[:]), recoveryAnswerBytes(s.Policy.Cluster, binding.key, binding.challenge, envelope.Body), envelope.Signature) ||
		t.Schema != 1 || t.Cluster != s.Policy.Cluster || t.Issuer != s.Self.Public || t.SessionKey != binding.key || t.Challenge != binding.challenge || t.Nonce == ([32]byte{}) ||
		t.IssuedAt > now.Unix() || t.Deadline <= now.Unix() || t.Deadline-t.IssuedAt != 300 || !ed25519.Verify(ed25519.PublicKey(s.Self.Public[:]), recoveryTicketBytes(t), t.Signature) {
		return denied
	}
	u, known := c.User(t.User)
	card, ok := recoverableCard(c, u)
	if !known || !ok || u.Username != t.Username || card.ID != t.Card || card.Revision != t.CardRevision || remote == "" || s.RecoveryReporter == nil {
		return denied
	}
	if !s.Credentials.RecoveryWrite(now) {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	opened, err := s.Credentials.RecoveryCard(ctx, s.Policy.Cluster, u, card, remote, now)
	if err != nil {
		return denied
	}
	serialOK, match := opened.Check(q.Serial, t.Question, q.Answers)
	opened.Destroy()
	if !serialOK {
		// Not this card: no attempt is counted, nothing is written.
		return denied
	}
	report := control.RecoveryReport{Kind: control.RecoveryAttempt, User: u.ID, Card: card.ID, CardRevision: card.Revision, Ok: match}
	var next recoverycard.Card
	defer next.Destroy()
	if match {
		if next, err = recoverycard.New(rand.Reader); err != nil {
			return Reply{Schema: 1, Code: "unavailable"}
		}
		var id [6]byte
		if _, err = rand.Read(id[:]); err != nil {
			return Reply{Schema: 1, Code: "unavailable"}
		}
		credential := "card-" + hex.EncodeToString(id[:])
		ref, err := s.Credentials.SealRecoveryCard(ctx, s.Policy.Cluster, u.ID, credential, next, now)
		if err != nil {
			return Reply{Schema: 1, Code: "unavailable"}
		}
		report.Next = &access.Credential{ID: credential, Method: access.RecoveryCard, VerifierRef: ref, Enabled: true, Recovery: &access.RecoveryState{Serial: next.Serial, IssuedAt: now.Unix()}}
	}
	// The result is committed before it is answered, so a count cannot be
	// skipped by dropping the connection.
	code, err := s.RecoveryReporter(ctx, report)
	if err != nil {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	if code != state.Applied {
		return denied // another answer moved the card first
	}
	if !match {
		return sessionlessReply(api.RecoveryResult{Left: max(0, int(recoverycard.MaxFailures)-int(card.Recovery.Failures))})
	}
	view, err := s.authenticationView(ctx)
	if err != nil {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	p, err := s.Policy.Current(view.State)
	if err != nil {
		return denied
	}
	current, err := p.Catalog(view.State)
	if err != nil {
		return denied
	}
	live, _ := current.User(u.ID)
	issued, ok := recoverableCard(current, live)
	if !ok || issued.ID != report.Next.ID {
		return denied
	}
	now = time.Now()
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return denied
	}
	session := access.Session{Schema: 1, ID: "r" + hex.EncodeToString(nonce[:]), Cluster: p.Cluster, User: live.ID, Credential: issued.ID, AccountRevision: current.AuthRevision(live), CredentialRevision: current.SessionCredentialRevision(issued), Key: binding.key, Issuer: s.Self.Public, IssuerEpoch: 1, IssuedAt: now.Unix(), ExpiresAt: now.Unix() + access.RecoverySessionSeconds, Scopes: recoveryScopes()}
	session.Signature = ed25519.Sign(s.Self.Private, access.SessionBytes(session))
	if current.VerifyAuthenticationSession(session, p.Cluster, p.Issuer(s.Self.Public), now.Unix()) != nil {
		return denied
	}
	sheet := &api.RecoveryCardSheet{Serial: next.Serial, IssuedAt: report.Next.Recovery.IssuedAt, Values: next.Values}
	return sessionlessReply(api.RecoveryResult{Matched: true, Session: &session, Card: sheet})
}

// RecoveryChallenge asks a voter which cells of username's card to answer.
// The ticket is bound to selected's connection; answer it there with
// RecoveryAnswer before the connection is replaced.
func (c Client) RecoveryChallenge(ctx context.Context, target sfcp.Peer, username string) (api.RecoveryTicket, sfcp.Peer, error) {
	if c.Self == nil {
		return api.RecoveryTicket{}, target, sfcp.ErrAdmission
	}
	body, err := sessionlessRequest(api.RecoveryChallengeMethod, api.RecoveryChallengeQuery{Username: username})
	if err != nil {
		return api.RecoveryTicket{}, target, err
	}
	reply, selected, err := c.loginChallenge(ctx, target, body)
	if err != nil {
		return api.RecoveryTicket{}, selected, err
	}
	t, ok := replyData[api.RecoveryTicket](reply)
	if !ok {
		return api.RecoveryTicket{}, selected, sfcp.ErrFrame
	}
	if t.Issuer != [32]byte(selected.Key) || t.Cluster != c.Cluster || t.SessionKey != c.Self.Public || t.Username != username || !ed25519.Verify(ed25519.PublicKey(t.Issuer[:]), recoveryTicketBytes(t), t.Signature) {
		return api.RecoveryTicket{}, selected, sfcp.ErrAdmission
	}
	return t, selected, nil
}

// RecoveryAnswer sends the card's serial and the asked cells to the voter
// that issued t. It is never retried or relayed: each send may count.
func (c Client) RecoveryAnswer(ctx context.Context, selected sfcp.Peer, t api.RecoveryTicket, serial string, answers recoverycard.Answer) (api.RecoveryResult, error) {
	if c.Self == nil || t.Issuer != [32]byte(selected.Key) || t.SessionKey != c.Self.Public {
		return api.RecoveryResult{}, sfcp.ErrAdmission
	}
	body, err := sessionlessRequest(api.RecoveryAnswerMethod, api.RecoveryAnswerQuery{Ticket: t, Serial: serial, Answers: answers})
	if err != nil {
		return api.RecoveryResult{}, err
	}
	defer clear(body)
	reply, _, err := c.exchange(ctx, selected, func(conn *sfcp.Session) (Envelope, error) {
		if conn.PeerChallenge() != t.Challenge {
			return Envelope{}, sfcp.ErrAdmission
		}
		return Envelope{Body: body, Signature: ed25519.Sign(c.Self.Private, recoveryAnswerBytes(c.Cluster, c.Self.Public, t.Challenge, body))}, nil
	}, false)
	if err != nil {
		return api.RecoveryResult{}, err
	}
	result, ok := replyData[api.RecoveryResult](reply)
	if !ok {
		if reply.Code == "denied" {
			return api.RecoveryResult{}, ErrRecoveryRefused
		}
		return api.RecoveryResult{}, sfcp.ErrFrame
	}
	if result.Matched && (result.Session == nil || result.Card == nil || result.Session.User != t.User || result.Session.Issuer != t.Issuer || c.Verify(*result.Session) != nil) {
		return api.RecoveryResult{}, sfcp.ErrAdmission
	}
	return result, nil
}

// ErrRecoveryRefused is the one answer for every recovery the cluster will
// not take: no such account or card, a locked or suspended card, a serial
// that is not this card's.
var ErrRecoveryRefused = errors.New("복구할 수 없습니다")

// recoverySessionMethod lists the session methods a recovery session may
// call: reading its own account, the owner steps of a new password and the
// signed change itself (whose action the FSM checks again).
func recoverySessionMethod(method string) bool {
	switch method {
	case api.WhoamiMethod.Name, api.MyCredentialsMethod.Name,
		api.SubmitMethod.Name, api.ResultMethod.Name, api.ResumeMethod.Name,
		api.InitialCredentialProfileMethod.Name, api.InitialCredentialStageMethod.Name, api.InitialCredentialObserveMethod.Name:
		return true
	}
	return false
}
