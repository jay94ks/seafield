// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A watch answers "invalid" for a request it cannot decode, and a caller
// whose connection binding fails gets "denied" before the state is read:
// the "unavailable" of an unreadable state reaches only a bound caller. The
// service has no Engine, so reaching the state read would panic.
func TestChangeWatchCodesBeforeTheStateRead(t *testing.T) {
	recovery := &access.Session{Scopes: []access.Scope{{Actions: []access.Action{access.Recover}}}}
	valid, _ := json.Marshal(ChangeWatchRequest{Schema: 1, Nonce: [32]byte{1}})
	for _, tc := range []struct {
		name string
		body []byte
		env  Envelope
		want string
	}{
		{"undecodable request", []byte(`{"Schema":1,"Unknown":true}`), Envelope{Session: recovery}, "invalid"},
		{"out of range request", []byte(`{"Schema":2}`), Envelope{}, "invalid"},
		{"binding refused", valid, Envelope{Session: recovery}, "denied"},
	} {
		tc.env.Body = tc.body
		raw, _ := json.Marshal(tc.env)
		header := sha256.Sum256(raw)
		frame := sfcp.Frame{Purpose: sfcp.ChangeWatch, Kind: 1, Request: 9, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: header[:]}}}
		stream := new(validationStream)
		s := Service{Changes: &ChangeFeed{}}
		if err := s.handleChangeWatch(context.Background(), nil, stream, frame); err != nil {
			t.Fatal(tc.name, err)
		}
		f, err := sfcp.ReadFrame(stream, sfcp.MaxBody)
		var reply ChangeWatchReply
		if err != nil || json.Unmarshal(f.Fields[0].Value, &reply) != nil || reply.Code != tc.want {
			t.Fatalf("%s: got %q %v, want %s", tc.name, reply.Code, err, tc.want)
		}
	}
}
