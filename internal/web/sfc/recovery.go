// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/recoverycard"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Recovery cards (docs/reference/web-api/65-recovery-cards.md,
// devel/design/credential-recovery-cards.md). The cells of a card come in
// one reply and are never kept: RecoveryCardSheet refuses JSON and
// printing, and the caller clears it with Destroy once it has answered.

// RecoveryTicket is a voter's question for one card, bound to the Conn's
// session key and its connection; answer it on the same Conn.
type RecoveryTicket = api.RecoveryTicket

// RecoveryAnswers are the asked cells' values in asking order.
type RecoveryAnswers = recoverycard.Answer

// RecoveryCardSheet is a card's printed values, shown once.
type RecoveryCardSheet struct {
	Serial   string
	IssuedAt int64
	Values   [recoverycard.Cells]uint8
}

func (RecoveryCardSheet) MarshalJSON() ([]byte, error) { return nil, errors.New("recovery card") }
func (RecoveryCardSheet) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[redacted recovery card]")
}

// Destroy clears the values.
func (c *RecoveryCardSheet) Destroy() {
	if c != nil {
		clear(c.Values[:])
	}
}

func sheetOf(s *api.RecoveryCardSheet) *RecoveryCardSheet {
	if s == nil {
		return nil
	}
	out := &RecoveryCardSheet{Serial: s.Serial, IssuedAt: s.IssuedAt, Values: s.Values}
	clear(s.Values[:])
	return out
}

// RecoveryResult is a counted answer. A right one carries the new card;
// the Conn then holds the recovery session (Scope recover). Left is how
// many wrong answers the card still takes (0: locked for good).
type RecoveryResult struct {
	Matched bool
	Left    int
	Card    *RecoveryCardSheet
	Session Session
}

// FirstRecoveryCard is a sealed first card: Credential is its catalog line
// for the change that adds the account's first key or password (its
// RecoveryCard), Card its values.
type FirstRecoveryCard struct {
	Credential Credential
	Card       RecoveryCardSheet
}

// StagedPassword is a provider-sealed password not yet on the account:
// Fact is the issue-initial-credential payload, Expected its revision.
type StagedPassword struct {
	Fact     credentials.InitialFact
	Expected uint64
}

// --- real ---

func (c *realConn) RecoveryChallenge(ctx context.Context, username string) (RecoveryTicket, error) {
	const m = "recovery-challenge"
	_, done, err := c.open(ctx, m, false)
	if err != nil {
		return RecoveryTicket{}, err
	}
	defer done()
	t, selected, err := c.c.RecoveryChallenge(ctx, c.peer, username)
	if err != nil {
		return RecoveryTicket{}, recoveryError(m, err)
	}
	c.mu.Lock()
	c.recovery, c.selected, c.session, c.ticket, c.loginKey = &t, selected, nil, nil, [32]byte{}
	c.mu.Unlock()
	return t, nil
}

func (c *realConn) RecoveryAnswer(ctx context.Context, t RecoveryTicket, serial string, answers RecoveryAnswers) (RecoveryResult, error) {
	const m = "recovery-answer"
	_, done, err := c.open(ctx, m, false)
	if err != nil {
		return RecoveryResult{}, err
	}
	defer done()
	c.mu.Lock()
	pending, selected := c.recovery, c.selected
	c.recovery = nil
	c.mu.Unlock()
	if pending == nil || pending.Nonce != t.Nonce || pending.Card != t.Card {
		return RecoveryResult{}, fail(m, CodeExpired, "no pending recovery ticket")
	}
	r, err := c.c.RecoveryAnswer(ctx, selected, t, serial, answers)
	if err != nil {
		return RecoveryResult{}, recoveryError(m, err)
	}
	out := RecoveryResult{Matched: r.Matched, Left: r.Left, Card: sheetOf(r.Card)}
	if r.Matched {
		out.Session = *r.Session
		c.setSession(*r.Session, [32]byte{})
	}
	return out, nil
}

// recoveryError: every refusal of the recovery entrance is denied.
func recoveryError(m string, err error) error {
	if errors.Is(err, userauth.ErrRecoveryRefused) {
		return fail(m, CodeDenied, "")
	}
	return realError(m, err)
}

// RecoveryCardNew asks the voter that issued this login (it is never
// relayed) for user's first card.
func (c *realConn) RecoveryCardNew(ctx context.Context, user string) (FirstRecoveryCard, error) {
	const m = "recovery-card-new"
	s, done, err := c.open(ctx, m, true)
	if err != nil {
		return FirstRecoveryCard{}, err
	}
	defer done()
	c.mu.Lock()
	voter := c.selected
	c.mu.Unlock()
	if [32]byte(voter.Key) != s.Issuer {
		voter = c.peer
	}
	r, err := c.c.RecoveryCardNew(ctx, voter, s, user)
	if err != nil {
		return FirstRecoveryCard{}, realError(m, err)
	}
	out := FirstRecoveryCard{Credential: r.Credential, Card: *sheetOf(&r.Card)}
	return out, nil
}

// StageOwnPassword seals password for the session's own account in the
// builtin store of the voter that issued the session. The caller submits
// issue-initial-credential with Fact.
func (c *realConn) StageOwnPassword(ctx context.Context, password []byte) (StagedPassword, error) {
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
	// The builtin store, on the voter that issued the session (like
	// sfcli recover): a recovery session may not ask for the profile.
	c.mu.Lock()
	owner := c.selected
	c.mu.Unlock()
	if [32]byte(owner.Key) != s.Issuer {
		owner = c.peer
	}
	r := credentials.InitialRequest{Schema: 1, Cluster: c.c.Cluster, Owner: [32]byte(owner.Key), User: u.ID, Username: u.Username, Credential: PasswordCredential(time.Now()), Profile: credentials.BuiltinProfile, Method: access.Password, ExpectedUserRevision: u.Revision, At: time.Now().Unix()}
	if _, err = rand.Read(r.Operation[:]); err != nil || !r.Valid() {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	reply, err := c.c.StageInitialCredential(ctx, owner, s, r, password)
	clear(reply.Token)
	if err != nil {
		return StagedPassword{}, realError(m, err)
	}
	return StagedPassword{Fact: reply.Fact, Expected: r.ExpectedUserRevision}, nil
}

// PasswordCredential is a new password's credential ID.
func PasswordCredential(now time.Time) string {
	return "password-" + now.UTC().Format("20060102150405")
}

// --- fake ---

// fakeRecovery is a recovery question the fake asked on a Conn.
type fakeRecovery struct {
	ticket RecoveryTicket
}

// fakeSealedCard is a card the fake sealed for a user and not yet put on
// the account (RecoveryCardNew).
type fakeSealedCard struct {
	user string
	card recoverycard.Card
}

func (w *world) cardOf(u *fakeUser) (int, bool) {
	for i, cr := range u.rec.Credentials {
		if cr.Method == access.RecoveryCard {
			return i, true
		}
	}
	return 0, false
}

func (c *fakeConn) RecoveryChallenge(ctx context.Context, username string) (RecoveryTicket, error) {
	const m = "recovery-challenge"
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if err := c.begin(ctx, m, false); err != nil {
		return RecoveryTicket{}, err
	}
	if !c.f.issuer {
		return RecoveryTicket{}, fail(m, CodeNotSessionIssuer, "")
	}
	w := c.f.w
	u := w.byName(username)
	if u == nil || !u.rec.Enabled || u.card == nil {
		return RecoveryTicket{}, fail(m, CodeDenied, "")
	}
	i, ok := w.cardOf(u)
	cr := u.rec.Credentials[i]
	if !ok || !cr.Enabled || cr.Recovery == nil || cr.Recovery.Locked {
		return RecoveryTicket{}, fail(m, CodeDenied, "")
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return RecoveryTicket{}, err
	}
	now := c.f.now().Unix()
	t := RecoveryTicket{Schema: 1, Cluster: w.cluster, User: u.rec.ID, Username: u.rec.Username, Card: cr.ID, CardRevision: cr.Revision, SessionKey: pub32(key),
		Question: recoverycard.Positions(u.card.QuestionKey, cr.ID), Nonce: random32(), Challenge: random32(), Issuer: pub32(w.issuer), IssuedAt: now, Deadline: now + 300}
	c.recovery = &fakeRecovery{ticket: t}
	c.session, c.ticket, c.key = nil, nil, key
	return t, nil
}

func (c *fakeConn) RecoveryAnswer(ctx context.Context, t RecoveryTicket, serial string, answers RecoveryAnswers) (RecoveryResult, error) {
	const m = "recovery-answer"
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if err := c.begin(ctx, m, false); err != nil {
		return RecoveryResult{}, err
	}
	p := c.recovery
	c.recovery = nil
	if p == nil || p.ticket.Nonce != t.Nonce || p.ticket.Card != t.Card {
		return RecoveryResult{}, fail(m, CodeExpired, "no pending recovery ticket")
	}
	w := c.f.w
	u := w.users[t.User]
	if u == nil || u.card == nil || c.f.now().Unix() >= t.Deadline {
		return RecoveryResult{}, fail(m, CodeDenied, "")
	}
	i, ok := w.cardOf(u)
	if !ok || u.rec.Credentials[i].ID != t.Card || u.rec.Credentials[i].Recovery.Locked || !u.rec.Credentials[i].Enabled {
		return RecoveryResult{}, fail(m, CodeDenied, "")
	}
	serialOK, match := u.card.Check(serial, p.ticket.Question, answers)
	if !serialOK {
		return RecoveryResult{}, fail(m, CodeDenied, "")
	}
	rec := cloneUser(u.rec)
	w.root++
	rec.Revision = w.root
	cur := *rec.Credentials[i].Recovery
	if !match {
		left := max(0, int(recoverycard.MaxFailures)-int(cur.Failures))
		if recoverycard.Locks(cur.Failures) {
			cur.Locked = true
		}
		cur.Failures++
		rec.Credentials[i].Recovery = &cur
		u.rec = rec
		return RecoveryResult{Left: left}, nil
	}
	next, err := recoverycard.New(rand.Reader)
	if err != nil {
		return RecoveryResult{}, fail(m, CodeUnavailable, "")
	}
	line := Credential{ID: fakeCardID(), Method: access.RecoveryCard, VerifierRef: "fake-card", Enabled: true, Recovery: &access.RecoveryState{Serial: next.Serial, IssuedAt: c.f.now().Unix()}}
	rec.Credentials[i] = line
	u.rec, u.card = rec, &next
	sheet := &RecoveryCardSheet{Serial: next.Serial, IssuedAt: line.Recovery.IssuedAt, Values: next.Values}
	now := c.f.now().Unix()
	s := Session{Schema: 1, ID: "r" + fakeCardID()[5:], Cluster: w.cluster, User: u.rec.ID, Credential: line.ID, AccountRevision: u.rec.Revision,
		Key: t.SessionKey, Issuer: pub32(w.issuer), IssuerEpoch: 1, IssuedAt: now, ExpiresAt: now + access.RecoverySessionSeconds,
		Scopes: []access.Scope{{Tenant: "*", Actions: []access.Action{access.Recover}}}}
	s.Signature = ed25519.Sign(w.issuer, access.SessionBytes(s))
	c.session = &s
	return RecoveryResult{Matched: true, Card: sheet, Session: s}, nil
}

func (c *fakeConn) RecoveryCardNew(ctx context.Context, user string) (FirstRecoveryCard, error) {
	const m = "recovery-card-new"
	actor, err := c.lockSession(ctx, m)
	if err != nil {
		return FirstRecoveryCard{}, err
	}
	defer c.unlock()
	w := c.f.w
	u := w.users[user]
	if u == nil || u.rec.ID != actor && !w.admin(actor) || u.rec.AutomationOnly || u.rec.PrimarySeen || fakeHasPrimary(u.rec) {
		return FirstRecoveryCard{}, fail(m, CodeDenied, "")
	}
	card, err := recoverycard.New(rand.Reader)
	if err != nil {
		return FirstRecoveryCard{}, fail(m, CodeUnavailable, "")
	}
	line := Credential{ID: fakeCardID(), Method: access.RecoveryCard, VerifierRef: "fake-card", Enabled: true, Recovery: &access.RecoveryState{Serial: card.Serial, IssuedAt: c.f.now().Unix()}}
	if w.sealedCards == nil {
		w.sealedCards = map[string]fakeSealedCard{}
	}
	w.sealedCards[line.ID] = fakeSealedCard{user: u.rec.ID, card: card}
	return FirstRecoveryCard{Credential: line, Card: RecoveryCardSheet{Serial: card.Serial, IssuedAt: line.Recovery.IssuedAt, Values: card.Values}}, nil
}

func fakeHasPrimary(u User) bool {
	for _, cr := range u.Credentials {
		if cr.Method == access.PrivateKey || cr.Method == access.Password || cr.Method == access.RecoveryCard {
			return true
		}
	}
	return false
}

// takeFirstCard puts a sealed first card on rec (being given its first
// key or password). nil card leaves rec as it is.
func (w *world) takeFirstCard(u *fakeUser, rec *User, card *Credential) error {
	if card == nil {
		return nil
	}
	sealed, ok := w.sealedCards[card.ID]
	if !ok || sealed.user != u.rec.ID || u.rec.PrimarySeen || fakeHasPrimary(u.rec) {
		return errForbidden
	}
	delete(w.sealedCards, card.ID)
	line := *card
	line.Enabled = true
	rec.Credentials = append(rec.Credentials, line)
	u.card = &sealed.card
	return nil
}

func (c *fakeConn) StageOwnPassword(ctx context.Context, password []byte) (StagedPassword, error) {
	const m = "initial-credential-stage"
	actor, err := c.lockSession(ctx, m)
	if err != nil {
		return StagedPassword{}, err
	}
	defer c.unlock()
	w := c.f.w
	u := w.users[actor]
	r := credentials.InitialRequest{Schema: 1, Cluster: w.cluster, Owner: pub32(w.issuer), User: u.rec.ID, Username: u.rec.Username, Credential: PasswordCredential(c.f.now()), Profile: "builtin", Method: access.Password, ExpectedUserRevision: u.rec.Revision, At: c.f.now().Unix()}
	_, _ = rand.Read(r.Operation[:])
	if !r.Valid() || len(password) == 0 {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	fact, err := credentials.SignInitialFact(r, w.issuer)
	if err != nil {
		return StagedPassword{}, fail(m, CodeInvalid, "password")
	}
	if w.invites == nil {
		w.invites = map[string]fakeInvite{}
	}
	w.invites[hex.EncodeToString(r.Operation[:])] = fakeInvite{user: u.rec.ID, credential: r.Credential, token: string(password), password: true}
	return StagedPassword{Fact: fact, Expected: r.ExpectedUserRevision}, nil
}

func fakeCardID() string {
	b := random32()
	return "card-" + hex.EncodeToString(b[:6])
}
