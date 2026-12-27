// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func TestPlanRejectionKeepsOnlySymbolicInputCode(t *testing.T) {
	for _, code := range []string{"VOLUME_NOT_MOVABLE", "INVALID_FIELD", "bad\ncode", strings.Repeat("X", 65), ""} {
		r := appPlanErrorReply(&deployment.InputError{Code: code, Path: "private-value"})
		raw, err := json.Marshal(r)
		if err != nil || strings.Contains(string(raw), "private-value") {
			t.Fatal("plan reply exposed a private path", err)
		}
		cause := appPlanInputCause(r)
		if validInputCode(code) {
			var input *deployment.InputError
			if !errors.As(cause, &input) || input.Code != code || input.Path != "" || !strings.Contains((&Error{Code: r.Code, Phase: sfcp.Completed, Cause: cause}).Error(), code) {
				t.Fatal("safe planner code lost", cause)
			}
		} else if cause != nil || r.InputCode != "" {
			t.Fatal("arbitrary text admitted as a planner code")
		}
	}
	for _, tc := range []struct {
		err  error
		code string
	}{{access.ErrDenied, "denied"}, {access.ErrConflict, "conflict"}, {errors.New("private-value"), "invalid"}} {
		r := appPlanErrorReply(tc.err)
		if r.Code != tc.code || r.InputCode != "" || appPlanInputCause(r) != nil {
			t.Fatal("authority/unknown failure reclassified", r.Code)
		}
	}
}

func TestBareInputsRefusalCarriesItsCheckAsInputCode(t *testing.T) {
	reply := appPlanErrorReply(deployment.ErrInputs)
	if reply.Code != "invalid" || reply.InputCode != "INPUTS_CONFLICT" {
		t.Fatal("bare inputs refusal", reply)
	}
	_, err := deployment.DecodeBlueprint([]byte("{}"))
	reply = appPlanErrorReply(err)
	if reply.InputCode != "INPUTS_DECODE_HEADER" {
		t.Fatal("staged inputs refusal", reply)
	}
}

func TestPlanLimitRefusalSaysTheServerAndTheLimit(t *testing.T) {
	const detail = "server a has 0 consumers allowed, at least 1 is needed"
	reply := appPlanErrorReply(&deployment.InputError{Code: "NODE_CONNECTIONS_NOT_ALLOWED", Path: detail})
	err := &Error{Code: reply.Code, Phase: sfcp.Completed, Cause: appPlanInputCause(reply), Refusal: reply.Refusal}
	if !strings.Contains(err.Error(), "NODE_CONNECTIONS_NOT_ALLOWED: "+detail) {
		t.Fatal(err)
	}
}
