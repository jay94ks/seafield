// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A typed method's Request carries only its header and Params, and Params
// decodes strictly into the method's own type.
func TestTypedMethodRequestShape(t *testing.T) {
	ok := Request{Schema: 1, Method: "certificates", Params: json.RawMessage(`{}`)}
	if _, typed, valid := ok.typedMethod(); !typed || !valid || !ok.validShape() {
		t.Fatal("valid typed request refused")
	}
	for name, r := range map[string]Request{
		"no params":      {Schema: 1, Method: "certificates"},
		"unknown field":  {Schema: 1, Method: "certificates", Params: json.RawMessage(`{"Nope":1}`)},
		"other spelling": {Schema: 1, Method: "certificates", Params: json.RawMessage(`{ }`)},
		"untyped":        {Schema: 1, Method: "app-source", Params: json.RawMessage(`{}`)},
	} {
		if r.validShape() {
			t.Fatal(name, "accepted")
		}
	}
}

// validShape is the request shape check serve makes first: a typed method
// carrying only its header and valid Params.
func (r Request) validShape() bool {
	_, typed, ok := r.typedMethod()
	return typed && ok
}

// rawQuery sends r exactly as built, for tests that show what the server
// does with a request the typed client would not send.
func rawQuery(ctx context.Context, c Client, target sfcp.Peer, session access.Session, r Request) (Reply, error) {
	if c.Verify(session) != nil {
		return Reply{}, sfcp.ErrAdmission
	}
	body, err := requestBody(r)
	if err != nil {
		return Reply{}, err
	}
	reply, _, err := c.exchange(ctx, target, func(conn *sfcp.Session) (Envelope, error) {
		return Envelope{Body: body, Session: &session, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(session, conn.PeerChallenge(), body))}, nil
	}, true)
	return reply, err
}
