// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// The right to read the app marks nothing: the call is taken only from the
// web's socket, or from a member that passed such a call on.
func TestWebHandoverTakenIsTheWebsCall(t *testing.T) {
	if fromWeb(false, Envelope{}) || !fromWeb(true, Envelope{}) || !fromWeb(false, Envelope{Relay: &Relay{}}) {
		t.Fatal("fromWeb")
	}
	f := newVolumeFileWireFixture(t)
	f.session.Scopes = fullUserScopes()
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	s := Service{Engine: f.engines[0], Mesh: f.meshes[0], Self: f.nodes[0], Policy: f.policy}
	s.WebHandoverTaken = func(api.WebHandover) bool {
		t.Error("a call that did not come from the web reached the server's rows")
		return true
	}
	if err := f.meshes[0].OnManagement(sfcp.User, s.handle); err != nil {
		t.Fatal(err)
	}
	_, err := f.client.WebHandoverTaken(f.ctx, f.peers[0], f.session, api.WebHandover{Kind: api.WebHandoverStartGaveUp, Tenant: "team", App: "shop", Target: "task", Node: f.peers[0].ID})
	if err == nil {
		t.Fatal("answered a call over the network")
	}
}
