// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"errors"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Only a bounded symbolic code crosses the authenticated plan boundary. Paths,
// source text and arbitrary error strings can contain private app inputs.
func validInputCode(code string) bool {
	if len(code) == 0 || len(code) > 64 {
		return false
	}
	for _, ch := range code {
		if ch != '_' && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') {
			return false
		}
	}
	return true
}

// planLimitCodes are the plan refusals whose detail is written for the
// requester: a server, the value it has and the limit.
var planLimitCodes = map[string]bool{
	"NODE_CONNECTIONS_NOT_ALLOWED": true,
	"TUNNEL_QUEUE_TOO_SMALL":       true,
	"DNS_GROUPS_FULL":              true,
	"CONSUMER_LIMIT_REACHED":       true,
	"VOLUME_CONSUMERS_FULL":        true,
}

func appPlanErrorReply(err error) Reply {
	reply := Reply{Schema: 1, Code: "invalid"}
	if errors.Is(err, access.ErrDenied) {
		reply.Code = "denied"
	} else if errors.Is(err, access.ErrConflict) {
		reply.Code = "conflict"
	} else {
		var input *deployment.InputError
		if errors.As(err, &input) && validInputCode(input.Code) {
			reply.InputCode = input.Code
			reply.Resource, reply.Needed, reply.Free = input.Resource, input.Needed, input.Free
			if input.Budget != "" {
				reply.Refusal = &api.Refusal{Code: input.Code, Reason: input.Budget}
			} else if planLimitCodes[input.Code] && input.Path != "" {
				reply.Refusal = &api.Refusal{Code: input.Code, Reason: input.Path}
			}
		} else if code, ok := deployment.InputsRefusalCode(err); ok && validInputCode(code) {
			// The bare "input scope, approval, ownership or projection
			// conflict" now says which check refused (symbolic only).
			reply.InputCode = code
		}
	}
	return reply
}

func appPlanInputCause(reply Reply) error {
	if reply.Code != "ok" && validInputCode(reply.InputCode) {
		return &deployment.InputError{Code: reply.InputCode, Resource: reply.Resource, Needed: reply.Needed, Free: reply.Free}
	}
	return nil
}
