// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

// A deploy whose accept the server refused never started; op show/resume
// says so with the saved result instead of "the server has not started it".
func TestComposeRejectedPhaseFindsTheRefusedStep(t *testing.T) {
	issuer, _ := identity.Ephemeral()
	self, _ := identity.Ephemeral()
	t.Cleanup(func() { clear(issuer.Private); clear(self.Private) })
	c := userauth.Client{Self: self, Cluster: [32]byte{85}, Peers: []sfcp.Peer{{ID: "node", Endpoint: "127.0.0.1:7443", Policy: sfcp.Policy{Key: sfcp.Identity(issuer.Public), Respond: true}}}}
	now := time.Now().Unix()
	ss := access.Session{Schema: 1, ID: "session", Cluster: c.Cluster, User: "alice", Credential: "key", AccountRevision: 1, Key: self.Public, Issuer: issuer.Public, IssuerEpoch: 1, IssuedAt: now, ExpiresAt: now + 3600, Scopes: []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read, access.Deploy}}}}
	ss.Signature = ed25519.Sign(issuer.Private, access.SessionBytes(ss))
	s := &session{Client: c, Target: c.Peers[0], Stored: userauth.Stored{Session: ss}, Home: t.TempDir()}
	intent := userauth.ComposeIntent{ID: "redeploy", Length: 10}
	intent.Scope.App = "web"
	record := func(name, action string, payload any, code state.Code) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		op := control.UserOperation{Schema: 1, Session: ss, At: now, Epoch: 1, RootRevision: 7, RequestID: "compose/redeploy/" + name, Change: control.Change{Schema: 1, Action: action, Principal: ss.User, Payload: raw}}
		op.Signature = ed25519.Sign(self.Private, control.OperationBytes(op))
		if _, err := userauth.StageOperation(s.Home, c, op); err != nil {
			t.Fatal(err)
		}
		if err := userauth.RecordOperationResult(s.Home, c, ss, op, state.Result{Code: code, Index: 8, Revision: 8}); err != nil {
			t.Fatal(err)
		}
	}
	if phase, r := composeRejectedPhase(s, intent); r != nil {
		t.Fatal("nothing sent, but a refusal found", phase)
	}
	record("upload", "begin-app-upload", control.AppUploadBegin{Tenant: "tenant", App: "web", Deployment: "web", ID: "redeploy", Length: 10}, state.Applied)
	record("part-000", "put-app-part", control.AppUploadPart{Tenant: "tenant", ID: "redeploy", Data: []byte("0123456789")}, state.Applied)
	if phase, r := composeRejectedPhase(s, intent); r != nil {
		t.Fatal("applied steps reported as refused", phase)
	}
	record("accept", "begin-app", control.AppBegin{Tenant: "tenant", App: "web", Deployment: "web", Upload: "redeploy", Operation: "redeploy"}, state.ConditionFailed)
	phase, r := composeRejectedPhase(s, intent)
	if phase != "accept" || r == nil || r.Code != state.ConditionFailed {
		t.Fatal("refused accept not found", phase, r)
	}
	if st, _ := changeState(*r, false); st != "failed" {
		t.Fatal("a refused deploy is not failed", st)
	}
}
