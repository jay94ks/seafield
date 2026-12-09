// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// OperationParams carries one signed user operation: submit sends it for the
// first time, result asks for its retained receipt, and resume replays the
// same immutable command after an uncertain outcome.
type OperationParams struct{ Operation control.UserOperation }

func (p OperationParams) Valid() bool {
	_, err := p.Operation.SignedCommand()
	return err == nil
}

// OperationReply is what the operation methods answer in Data. A refusal
// may still carry the standalone extension code (Code "conflict").
type OperationReply struct {
	// Code, Node and RelayedBy come from the reply around Data; the client
	// fills them and they are not in Data.
	Code, Node, RelayedBy   string                           `json:"-"`
	Found                   bool                             `json:",omitempty"`
	Result                  *state.Result                    `json:",omitempty"`
	RootRevision            uint64                           `json:",omitempty"`
	OperationReason         *control.OperationReason         `json:",omitempty"`
	StandaloneExtension     *control.StandaloneExtensionPlan `json:",omitempty"`
	StandaloneExtensionCode string                           `json:",omitempty"`
	// Refusal names why a committed Result was refused, when the answering
	// server can tell (APPS_INVALID). Old clients skip it.
	Refusal *Refusal `json:",omitempty"`
}

var SubmitMethod = Method[OperationParams, OperationReply]{Name: "submit"}

var ResultMethod = Method[OperationParams, OperationReply]{Name: "result"}

var ResumeMethod = Method[OperationParams, OperationReply]{Name: "resume"}
