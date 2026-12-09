// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/recoverycard"
)

// Recovery cards (devel/design/credential-recovery-cards.md, X10
// account-recovery-cards-v1).
//
// A card is one Credential of Method RecoveryCard. Its cells live sealed in
// the builtin credential store (VerifierRef); the catalog holds only the
// printed serial and the failure count. A card never logs in: the recovery
// entrance checks it and opens a recovery session (Scope Recover).
//
// A new card appears only three ways (Jay 2026-11-30):
//   - with an account's first credential (generic changes, putUser),
//   - as the replacement after a successful recovery (RecoveryAttempt),
//   - when root shells of a majority of voters approve (RecoveryApprove).
//
// No other change may add a card to an account that already has
// credentials, or change a card's serial, failures or lock: a stolen
// session must not be able to swap the card and keep the account.

// RecoveryState is the public state of one recovery card.
type RecoveryState struct {
	Serial   string
	IssuedAt int64
	// Failures counts wrong answers to the current card. Above
	// recoverycard.MaxFailures the card is Locked for good; only a root
	// majority replaces it.
	Failures uint8 `json:",omitempty"`
	Locked   bool  `json:",omitempty"`
}

// RecoveryRequest collects root approvals for a new card. One per account.
type RecoveryRequest struct {
	ID string
	// At is the proposal time of the first approval (unix seconds). An
	// approval proposed more than RecoveryRequestSeconds later starts over.
	At        int64
	Approvers [][32]byte // node keys, sorted, distinct
}

// RecoveryRequestSeconds is how long root approvals wait for a majority.
const RecoveryRequestSeconds int64 = 24 * 3600

// Recover is the one action of a recovery session: replace the account's
// own lost credentials. It is only ever granted for Tenant "*", and only
// to a session opened by a recovery card.
const Recover Action = "recover"

// RecoverySessionSeconds bounds a recovery session.
const RecoverySessionSeconds int64 = 600

func validRecoveryCredential(v Credential) bool {
	r := v.Recovery
	return r != nil && v.PublicKey == ([32]byte{}) && len(v.VerifierRef) >= 1 && len(v.VerifierRef) <= 256 && !strings.ContainsAny(v.VerifierRef, "\x00\r\n") &&
		v.Operations == nil && v.VolumeFiles == nil && !v.OneTime && v.Label == "" &&
		recoverycard.ValidSerial(r.Serial) && r.IssuedAt > 0 && r.IssuedAt <= 1<<62 &&
		r.Failures <= recoverycard.MaxFailures+1 && (r.Failures > recoverycard.MaxFailures) == r.Locked
}

func validRecoveryRequest(r *RecoveryRequest) bool {
	if r == nil {
		return true
	}
	if !identifier(r.ID) || r.At <= 0 || r.At > 1<<62 || len(r.Approvers) == 0 || len(r.Approvers) > 64 {
		return false
	}
	for i, k := range r.Approvers {
		if k == ([32]byte{}) || i > 0 && bytes.Compare(r.Approvers[i-1][:], k[:]) >= 0 {
			return false
		}
	}
	return true
}

func recoveryCardOf(u User) (Credential, bool) {
	for _, v := range u.Credentials {
		if v.Method == RecoveryCard {
			return v, true
		}
	}
	return Credential{}, false
}

// RecoveryCards reports whether recovery cards are on.
func (c Catalog) RecoveryCards() bool { return c.recoveryCards }

// WithRecoveryCards turns recovery cards on, in the same entry as the
// change that carries the feature. It needs per-credential revisions on
// (account-credential-revisions-v1 comes first) and changes no record.
func (c Catalog) WithRecoveryCards() Catalog {
	if c.recoveryCards || !c.credentialRevisions {
		return c
	}
	n := c
	n.recoveryCards = true
	// The switch marks every account that already has a key or a password:
	// those get a card only through root approval.
	n.users = make(map[string]User, len(c.users))
	for id, u := range c.users {
		u.PrimarySeen = hasLastingCredential(u)
		n.users[id] = u
	}
	return n
}

// recoveryAllowed: an account holds a card or a root request only while
// recovery cards are on.
func (c Catalog) recoveryAllowed(u User) bool {
	if c.recoveryCards {
		return true
	}
	_, card := recoveryCardOf(u)
	return !card && u.RecoveryRequest == nil && !u.PrimarySeen
}

// recoveryUnchanged is the rule for every change that is not a recovery
// transition: the root request stays as it is, a card keeps its state, and
// a new card comes only with the account's first credential.
func (c Catalog) recoveryUnchanged(old User, existed bool, u User) bool {
	if existed && !equalRecoveryRequest(old.RecoveryRequest, u.RecoveryRequest) || !existed && u.RecoveryRequest != nil {
		return false
	}
	card, has := recoveryCardOf(u)
	if !has {
		return true // none, or deleted (an administrator may revoke a card)
	}
	if prev, had := recoveryCardOf(old); had && existed && prev.ID == card.ID {
		// Only Enabled may change (suspend and lift).
		prev.Enabled = card.Enabled
		return prev.Equal(card)
	}
	// A new card: only with the account's first lasting credential, fresh.
	return (!existed || !old.PrimarySeen && !hasLastingCredential(old)) && card.Enabled && card.Recovery.Failures == 0
}

// hasLastingCredential: the account holds a private key or a password
// (enabled or not). A one-time invitation token does not count, so the
// card comes to whoever sets the account's first key or password.
func hasLastingCredential(u User) bool {
	return slices.ContainsFunc(u.Credentials, func(v Credential) bool { return v.Method == PrivateKey || v.Method == Password })
}

// primarySeen is u's PrimarySeen after a change from old: once on, it
// stays on, whatever the change sends.
func (c Catalog) primarySeen(old, u User) bool {
	if !c.recoveryCards {
		return false
	}
	_, card := recoveryCardOf(u)
	return old.PrimarySeen || card || hasLastingCredential(u)
}

// withFirstCard puts card next to the first lasting credential being added
// to u (AddCredential, issue-initial-credential). nil leaves u as it is.
func (c Catalog) withFirstCard(old, u User, card *Credential) (User, error) {
	if card == nil {
		return u, nil
	}
	if !c.recoveryCards || u.AutomationOnly || old.PrimarySeen || hasLastingCredential(old) || card.Method != RecoveryCard || card.Recovery == nil {
		return u, ErrDenied
	}
	if _, has := recoveryCardOf(old); has {
		return u, ErrConflict
	}
	next := *card
	r := *card.Recovery
	next.Recovery, next.Revision = &r, 0
	u.Credentials = append(u.Credentials, next)
	return u, nil
}

func equalRecoveryRequest(a, b *RecoveryRequest) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.ID == b.ID && a.At == b.At && slices.Equal(a.Approvers, b.Approvers)
}

// RecoveryAttempt records the result of one answer to user's card, checked
// by a voter against the sealed cells. expected is the card's Revision the
// voter checked. A right answer destroys the card and puts next (a fresh
// card the voter sealed) in its place; a wrong one counts a failure, and
// the failure past recoverycard.MaxFailures locks the card for good.
func (c Catalog) RecoveryAttempt(user, card string, expected uint64, ok bool, next *Credential) (Catalog, error) {
	if !c.recoveryCards {
		return c, ErrInvalid
	}
	u, found := c.users[user]
	if !found || !u.Enabled || u.AutomationOnly {
		return c, ErrDenied
	}
	cur, has := recoveryCardOf(u)
	if !has || cur.ID != card || !cur.Enabled || cur.Recovery.Locked {
		return c, ErrDenied
	}
	if cur.Revision != expected {
		return c, ErrConflict
	}
	u.Credentials = ownCredentials(u.Credentials)
	i := slices.IndexFunc(u.Credentials, func(v Credential) bool { return v.ID == card })
	if ok {
		if next == nil || !freshCard(*next) || next.ID == cur.ID || next.VerifierRef == cur.VerifierRef || slices.ContainsFunc(u.Credentials, func(v Credential) bool { return v.ID == next.ID }) {
			return c, ErrInvalid
		}
		u.Credentials[i] = ownCredentials([]Credential{*next})[0]
	} else {
		if next != nil {
			return c, ErrInvalid
		}
		r := *u.Credentials[i].Recovery
		r.Failures++
		r.Locked = r.Failures > recoverycard.MaxFailures
		u.Credentials[i].Recovery = &r
	}
	expectedUser := u.Revision
	u.Revision = 0
	return c.putUser(expectedUser, u, true)
}

// freshCard: a card as issued (enabled, no failures).
func freshCard(v Credential) bool {
	return v.Method == RecoveryCard && v.Enabled && v.Recovery != nil && v.Recovery.Failures == 0 && !v.Recovery.Locked && v.Revision == 0
}

// RecoveryApproval is one voter's root approval for a new card. The first
// approval of a request names the account (User) and a fresh request ID;
// later approvals name the same ID. At is the proposal time, checked
// against the clock when proposed (the cluster clock skew window); the FSM reads no
// clock and compares it only with the request's own At.
type RecoveryApproval struct {
	User     string
	Request  string
	At       int64
	Approver [32]byte
	// Next is the new card. It must come with the approval that reaches the
	// majority, and only with that one: that voter made and sealed the
	// cells and hands the card file to its root shell.
	Next *Credential `json:",omitempty"`
}

// RecoveryApprovalOutcome tells the approving node what its entry did.
type RecoveryApprovalOutcome uint8

const (
	RecoveryApprovalCounted RecoveryApprovalOutcome = iota + 1 // waits for more voters
	RecoveryApprovalIssued                                     // majority reached, Next is the card
)

// RecoveryApprovalWouldIssue reports whether a's approval would reach the
// majority of voters, so its proposer knows to make and seal Next. The
// account's Revision guards the race: an entry built on an older view
// fails with ErrConflict and is built again.
func (c Catalog) RecoveryApprovalWouldIssue(a RecoveryApproval, voters [][32]byte) bool {
	u, found := c.users[a.User]
	if !found || !slices.Contains(voters, a.Approver) {
		return false
	}
	approvers := c.liveApprovers(u, a, voters)
	if approvers == nil {
		return false
	}
	return 2*len(approvers) > len(voters)
}

// liveApprovers is the request's approvers after a counts, limited to
// current voters, or nil if a cannot count (another live request, an
// expired or unknown ID, a second approval from the same node).
func (c Catalog) liveApprovers(u User, a RecoveryApproval, voters [][32]byte) [][32]byte {
	r := u.RecoveryRequest
	live := r != nil && a.At >= r.At && a.At-r.At <= RecoveryRequestSeconds
	var approvers [][32]byte
	switch {
	case live && r.ID == a.Request:
		approvers = slices.Clone(r.Approvers)
	case live:
		return nil // one request per account at a time
	case r != nil && r.ID == a.Request:
		return nil // expired: the operator starts a new request
	}
	if slices.Contains(approvers, a.Approver) {
		return nil
	}
	approvers = append(approvers, a.Approver)
	return slices.DeleteFunc(approvers, func(k [32]byte) bool { return !slices.Contains(voters, k) })
}

// RecoveryApprove adds one voter's root approval (the control layer has
// checked the node signature and that the request came from uid 0 on that
// node's own management socket). voters is the voter set at apply time.
// When the approvals of current voters pass half of voters, the account's
// card (locked, lost or missing) is destroyed and a.Next put in its place.
func (c Catalog) RecoveryApprove(a RecoveryApproval, voters [][32]byte) (Catalog, RecoveryApprovalOutcome, error) {
	if !c.recoveryCards {
		return c, 0, ErrInvalid
	}
	u, found := c.users[a.User]
	if !found || u.AutomationOnly || !identifier(a.Request) || a.At <= 0 || a.At > 1<<62 || a.Approver == ([32]byte{}) || !slices.Contains(voters, a.Approver) {
		return c, 0, ErrDenied
	}
	approvers := c.liveApprovers(u, a, voters)
	if approvers == nil {
		return c, 0, ErrConflict
	}
	expected := u.Revision
	u.Credentials = ownCredentials(u.Credentials)
	outcome := RecoveryApprovalCounted
	if 2*len(approvers) > len(voters) {
		next := a.Next
		if next == nil || !freshCard(*next) || slices.ContainsFunc(u.Credentials, func(v Credential) bool {
			return v.ID == next.ID || v.VerifierRef != "" && v.VerifierRef == next.VerifierRef
		}) {
			return c, 0, ErrConflict
		}
		u.Credentials = slices.DeleteFunc(u.Credentials, func(v Credential) bool { return v.Method == RecoveryCard })
		u.Credentials = append(u.Credentials, ownCredentials([]Credential{*next})[0])
		u.RecoveryRequest = nil
		outcome = RecoveryApprovalIssued
	} else {
		if a.Next != nil {
			return c, 0, ErrConflict
		}
		at := a.At
		if r := u.RecoveryRequest; r != nil && r.ID == a.Request {
			at = r.At
		}
		slices.SortFunc(approvers, func(x, y [32]byte) int { return bytes.Compare(x[:], y[:]) })
		u.RecoveryRequest = &RecoveryRequest{ID: a.Request, At: at, Approvers: approvers}
	}
	u.Revision = 0
	n, err := c.putUser(expected, u, true)
	if err != nil {
		return c, 0, err
	}
	return n, outcome, nil
}

// recoverySession: a session opened by a recovery card carries exactly the
// one Recover scope and lives at most RecoverySessionSeconds; no other
// session carries Recover.
func recoverySessionShape(s Session, v Credential) bool {
	recovery := len(s.Scopes) == 1 && s.Scopes[0].Tenant == "*" && slices.Equal(s.Scopes[0].Actions, []Action{Recover})
	if v.Method != RecoveryCard {
		return !slices.ContainsFunc(s.Scopes, func(sc Scope) bool { return slices.Contains(sc.Actions, Recover) })
	}
	return recovery && s.ExpiresAt-s.IssuedAt <= RecoverySessionSeconds && s.Approval == nil
}

// RecoveryRequestOwner finds the account a root request ID belongs to.
func (c Catalog) RecoveryRequestOwner(request string) (User, bool) {
	for _, u := range c.users {
		if u.RecoveryRequest != nil && u.RecoveryRequest.ID == request {
			return c.User(u.ID)
		}
	}
	return User{}, false
}

// IsRecoverySession reports whether s carries the Recover scope (whether
// it is still valid is VerifySession's question).
func IsRecoverySession(s Session) bool {
	return slices.ContainsFunc(s.Scopes, func(sc Scope) bool { return slices.Contains(sc.Actions, Recover) })
}

// FirstCardAllowed: actor (the account itself or a system administrator)
// may have a voter make user's first card now (recovery-card-new). The
// same rule holds again when the card is committed with the account's
// first key or password.
func (c Catalog) FirstCardAllowed(actor, user string) error {
	u, ok := c.User(user)
	if !ok || actor != user && !c.SystemAllowed(actor) {
		return ErrDenied
	}
	if _, has := recoveryCardOf(u); has || u.AutomationOnly || u.PrimarySeen || hasLastingCredential(u) {
		return ErrDenied
	}
	return nil
}

// UserCard is one account's card.
type UserCard struct {
	User string
	Card Credential
}

// NewRecoveryCards lists the cards in c that before did not have: each
// must already be sealed in the builtin store (control checks).
func (c Catalog) NewRecoveryCards(before Catalog) []UserCard {
	var out []UserCard
	for id, u := range c.users {
		card, ok := recoveryCardOf(u)
		if !ok {
			continue
		}
		if prev, had := recoveryCardOf(before.users[id]); had && prev.ID == card.ID {
			continue
		}
		out = append(out, UserCard{User: id, Card: card})
	}
	slices.SortFunc(out, func(a, b UserCard) int { return strings.Compare(a.User, b.User) })
	return out
}

// RecoveryAdditionAllowed: a card's recovery session adds at most one new
// key and one new password (design: two new credentials). A credential is
// new to the session when it is enabled and changed after the card was
// issued (its Revision is later than the card's).
func (c Catalog) RecoveryAdditionAllowed(user string, method Method) error {
	u, ok := c.User(user)
	if !ok {
		return ErrDenied
	}
	card, ok := recoveryCardOf(u)
	if !ok {
		return ErrDenied
	}
	for _, v := range u.Credentials {
		if v.Method == method && v.Enabled && v.Revision > card.Revision {
			return ErrDenied
		}
	}
	return nil
}
