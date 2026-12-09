// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	quic "github.com/quic-go/quic-go"
)

func TestRequestValidationRequiredPayloadsCannotCrossMethods(t *testing.T) {
	r := typedRequest(t, api.ContainerObserveMethod, api.ContainerObserveQuery{Tenant: "tenant", Query: containerops.Query{Schema: 1, Selection: containerops.Selection{App: "app", Service: "web"}, Kind: "top", MaxBytes: 16384}})
	if !r.validShape() {
		t.Fatal("valid method payload rejected")
	}
	r.Method = "whoami"
	if r.validShape() {
		t.Fatal("foreign payload accepted by another method")
	}
	d := checker.SourceDescriptor{Tenant: "tenant", Digest: [32]byte{1}, Length: 1, SDK: 1}
	for _, method := range []string{"checker-source-stage", "checker-source-recover"} {
		r, _ := stageRequest(method, api.CheckerStageQuery{Tenant: "tenant", Source: d, Upload: [32]byte{1}})
		if !r.validShape() {
			t.Fatal("nonzero original upload rejected")
		}
		zero, _ := stageRequest(method, api.CheckerStageQuery{Tenant: "tenant", Source: d})
		if zero.validShape() {
			t.Fatal("zero upload accepted")
		}
	}
	// Every method is typed: a name without a rule is refused, and an old
	// per-method field beside Params does not decode at all.
	if (Request{Method: "unknown"}).validShape() {
		t.Fatal("untyped method accepted")
	}
	for _, old := range []string{`"Tenant":"tenant"`, `"After":"cursor"`, `"Node":"node-a"`, `"Operation":{}`} {
		if strict([]byte(`{"Schema":1,"Method":"users","Params":{},`+old+`}`), &Request{}) == nil {
			t.Fatal("old request field decoded", old)
		}
	}
}

func TestRequestValidationCredentialAndSelectorBoundaries(t *testing.T) {
	for _, method := range []string{"credential-challenge", "credential-login"} {
		r := Request{Method: method}
		if !r.validCredentialFields(Envelope{}, 1) || r.validCredentialFields(Envelope{Session: &access.Session{}}, 1) || r.validCredentialFields(Envelope{}, 3) {
			t.Fatal("credential entry/relay contract changed", method)
		}
	}
	if !(Request{Method: "login"}).validCredentialFields(Envelope{}, 1) {
		t.Fatal("private-key login rejected")
	}
	if !(api.RaftStatusQuery{After: "next"}).Valid() || (api.RaftStatusQuery{After: strings.Repeat("a", 513)}).Valid() {
		t.Fatal("raft-status cursor bound changed")
	}
}

type validationStream struct{ bytes.Buffer }

func (*validationStream) Close() error                     { return nil }
func (*validationStream) SetDeadline(time.Time) error      { return nil }
func (*validationStream) CancelRead(quic.StreamErrorCode)  {}
func (*validationStream) CancelWrite(quic.StreamErrorCode) {}

func TestRequestValidationRejectsBeforeBindingAndClearsCredentialEnvelope(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(self.Private)
	service := Service{Self: self} // No Engine/connection: invalid shape must never reach effects/auth binding.
	for _, tc := range []struct {
		r       Request
		e       Envelope
		private bool
		code    string
	}{
		// Params that do not decode as the method's request: a format error,
		// answered before any state read or signature check.
		{r: Request{Method: "whoami", Params: []byte(`{"After":"foreign"}`)}, code: "invalid"},
		{r: Request{Method: "credential-login", Params: []byte(`{"Ticket":{"AuthMethod":"password"},"Secret":"cHJpdmF0ZS1wYXNzd29yZA=="}`)}, e: Envelope{Session: &access.Session{}}, private: true, code: "invalid"},
	} {
		tc.r.Schema = 1
		tc.r.Nonce = [32]byte{1}
		tc.e.Body, _ = json.Marshal(tc.r)
		raw, _ := json.Marshal(tc.e)
		digest := sha256.Sum256(raw)
		frame := sfcp.Frame{Purpose: sfcp.User, Kind: 1, Request: 55, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: digest[:]}}}
		stream := new(validationStream)
		if err := service.handle(context.Background(), nil, stream, frame); err != nil {
			t.Fatal(err)
		}
		response, err := sfcp.ReadFrame(stream, sfcp.MaxBody)
		var reply Reply
		if err != nil || json.Unmarshal(response.Fields[0].Value, &reply) != nil || reply.Code != tc.code || response.Request != 55 {
			t.Fatal("invalid request crossed guard", err, reply.Code)
		}
		if tc.private && !bytes.Equal(raw, make([]byte, len(raw))) {
			t.Fatal("credential envelope was not cleared")
		}
	}
}
