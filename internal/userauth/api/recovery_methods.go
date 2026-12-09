// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/recoverycard"
)

// Recovery with a recovery card (devel/design/credential-recovery-cards.md).
// Both methods are sessionless and answered only by a voter: anyone else
// answers not-session-issuer, and the client picks a voter. Nothing the
// person types is relayed between nodes.

// RecoveryChallengeQuery asks which cells of Username's card to answer.
type RecoveryChallengeQuery struct{ Username string }

func (q RecoveryChallengeQuery) Valid() bool { return q.Username != "" && len(q.Username) <= 63 }

// RecoveryTicket is a voter's question for one card, bound to the client's
// session key and the connection challenge, valid for 5 minutes. Question
// stays the same for the life of the card.
type RecoveryTicket struct {
	Schema                               uint8
	Cluster                              [32]byte
	User, Username, Card                 string
	CardRevision                         uint64
	Question                             recoverycard.Question
	SessionKey, Challenge, Nonce, Issuer [32]byte
	IssuedAt, Deadline                   int64
	Signature                            []byte
}

// RecoveryAnswerQuery answers a ticket: the card's full printed serial and
// the ten cells in asking order. The request is signed with the session
// key over its body.
type RecoveryAnswerQuery struct {
	Ticket  RecoveryTicket
	Serial  string
	Answers recoverycard.Answer
}

func (q RecoveryAnswerQuery) Valid() bool {
	return q.Serial != "" && len(q.Serial) <= 16 && q.Ticket.Card != ""
}

// RecoveryResult is a counted answer. A right one carries the recovery
// session (Scope Recover, 10 minutes) and the new card, shown once: the
// client saves it before anything else. A wrong one carries how many tries
// are left (0: the card is locked; only a root majority replaces it).
type RecoveryResult struct {
	Matched bool
	Left    int                `json:",omitempty"`
	Session *access.Session    `json:",omitempty"`
	Card    *RecoveryCardSheet `json:",omitempty"`
}

// RecoveryCardSheet is a new card as the owner downloads it.
type RecoveryCardSheet struct {
	Serial   string
	IssuedAt int64
	Values   [recoverycard.Cells]uint8
}

var RecoveryChallengeMethod = Method[RecoveryChallengeQuery, RecoveryTicket]{Name: "recovery-challenge"}

var RecoveryAnswerMethod = Method[RecoveryAnswerQuery, RecoveryResult]{Name: "recovery-answer"}

// RecoveryApproveQuery is one root approval for a new card, sent by
// `sfcli recovery approve` on a voter's own management socket. Root (uid
// 0) on that socket is the only caller it takes; there is no session.
// The first approval names Username; the others name the Request it got.
// Username with Request opens a request with that ID (the one the
// Username preview proposed) or, if another is open, is a conflict.
// DryRun shows what the approval would approve and writes nothing.
type RecoveryApproveQuery struct {
	Username string `json:",omitempty"`
	Request  string `json:",omitempty"`
	DryRun   bool   `json:",omitempty"`
}

func (q RecoveryApproveQuery) Valid() bool {
	return (q.Username != "" || q.Request != "") && len(q.Username) <= 63 && len(q.Request) <= 63
}

// RecoveryApproveReply says where a request stands. Card is set only on
// the approval that reached the majority: the new card, shown once, for
// root to hand to the owner.
type RecoveryApproveReply struct {
	Username string
	Request  string
	// CardState is none, active, suspended or locked; CardSerial its
	// first four characters.
	CardState  string
	CardSerial string `json:",omitempty"`
	RequestAt  int64  `json:",omitempty"`
	Approvals  int
	Needed     int
	Issued     bool
	Card       *RecoveryCardSheet `json:",omitempty"`
}

var RecoveryApproveMethod = Method[RecoveryApproveQuery, RecoveryApproveReply]{Name: "recovery-approve"}

// RecoveryCardNewQuery asks a voter for User's first recovery card, to be
// committed with the account's first key or password (add-credential's or
// issue-initial-credential's RecoveryCard). Only the account itself or a
// system administrator, and only while the account never had a key or
// password.
type RecoveryCardNewQuery struct {
	User string
}

// RecoveryCardNewReply is the sealed card's catalog line and, once, its
// cells. Nothing keeps the cells but the caller's card file.
type RecoveryCardNewReply struct {
	Credential access.Credential
	Card       RecoveryCardSheet
}

var RecoveryCardNewMethod = Method[RecoveryCardNewQuery, RecoveryCardNewReply]{Name: "recovery-card-new"}
