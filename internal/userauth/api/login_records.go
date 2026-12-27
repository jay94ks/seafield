// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/loginlog"
)

// A login's record is written only after its ticket's signature proves this
// node issued it for that account, so a forged or foreign ticket cannot add
// rows to someone's history. Unknown usernames never get that far.

// LoginBudget is how many more password or token attempts the answering
// server (the leader) admits for the caller's username now
// (credentials.Budget). Each server counts its own attempts.
type LoginBudget struct {
	Left, Max int
}

// LoginRecordsQuery is a page of the caller's own logins. It names no
// user: it is always the session's own.
type LoginRecordsQuery struct {
	After string `json:",omitempty"`
	Limit int
}

func (q LoginRecordsQuery) Valid() bool {
	return loginlog.Query{User: "-", After: q.After, Limit: q.Limit}.Valid()
}

// LoginRecordsReply is one page and, when the answering server counts
// attempts for the caller's username, its login budget.
type LoginRecordsReply struct {
	Page   loginlog.Page
	Budget *LoginBudget `json:",omitempty"`
}

var LoginRecordsMethod = Method[LoginRecordsQuery, LoginRecordsReply]{Name: "login-records"}

var OwnSessionsMethod = Method[NoParams, loginlog.Page]{Name: "own-sessions"}

// UserSessionsQuery names the account (its ID) whose open sessions a system
// administrator asks for.
type UserSessionsQuery struct {
	User string
}

func (q UserSessionsQuery) Valid() bool {
	return q.User != "" && loginlog.Query{User: q.User, Limit: 1}.Valid()
}

var UserSessionsMethod = Method[UserSessionsQuery, loginlog.Page]{Name: "user-sessions"}
