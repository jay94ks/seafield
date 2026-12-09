// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/credentials"

// CompatPasswordQuery stages one compat password on a voter (its Owner).
// Secret is the password.
type CompatPasswordQuery struct {
	Request credentials.CompatRequest
	Secret  []byte
}

func (q CompatPasswordQuery) Valid() bool {
	return q.Request.Valid() && len(q.Secret) > 0 && len(q.Secret) <= 1024
}

// CompatPasswordObserveQuery asks the voter what became of an earlier
// stage. It has no secret.
type CompatPasswordObserveQuery struct {
	Request credentials.CompatRequest
}

func (q CompatPasswordObserveQuery) Valid() bool { return q.Request.Valid() }

// CompatPasswordReply is the voter's signed fact, for set-compat-password.
type CompatPasswordReply struct {
	Fact credentials.CompatFact
}

var CompatPasswordStageMethod = Method[CompatPasswordQuery, CompatPasswordReply]{Name: "compat-password-stage"}

var CompatPasswordObserveMethod = Method[CompatPasswordObserveQuery, CompatPasswordReply]{Name: "compat-password-observe"}
