// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/credentials"
)

// InitialCredentialQuery stages one initial credential on its owner. Secret
// is the password for a password stage; a token stage sends none.
type InitialCredentialQuery struct {
	Request credentials.InitialRequest
	Secret  []byte `json:",omitempty"`
	// Current is the account's current password, for a Self request whose
	// account has one. The owner checks it and never stores or logs it.
	Current []byte `json:",omitempty"`
}

func (q InitialCredentialQuery) Valid() bool {
	return q.Request.Valid() && len(q.Secret) <= 1024 && len(q.Current) <= 1024 && (len(q.Current) == 0 || q.Request.Self)
}

// InitialCredentialObserveQuery asks the owner what became of an earlier
// stage. It has no secret.
type InitialCredentialObserveQuery struct {
	Request credentials.InitialRequest
}

func (q InitialCredentialObserveQuery) Valid() bool { return q.Request.Valid() }

// InitialCredentialReply is the owner's signed fact. Token is the generated
// token, only on a token stage.
type InitialCredentialReply struct {
	Fact  credentials.InitialFact
	Token []byte `json:",omitempty"`
}

// InitialCredentialProfileReply names the provider a server uses when the
// request names none.
type InitialCredentialProfileReply struct {
	Profile string
}

var InitialCredentialProfileMethod = Method[NoParams, InitialCredentialProfileReply]{Name: "initial-credential-profile"}

var InitialCredentialStageMethod = Method[InitialCredentialQuery, InitialCredentialReply]{Name: "initial-credential-stage"}

var InitialCredentialObserveMethod = Method[InitialCredentialObserveQuery, InitialCredentialReply]{Name: "initial-credential-observe"}
