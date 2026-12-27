// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/quic-go/quic-go"
)

// BackendSync carries an owner node's live ingress backends to a gateway and
// answers them: kind 1 asks (tag 1 request JSON, tag 2 its SHA-256), kind 2
// answers (tag 1 reply JSON, tag 2 the request digest). One request holds one
// backend or one page of the owner's whole set; the answer says what the
// gateway did with every item and the hash of what it holds of that owner.
// What the request means is the handler's judgment; nothing here keeps state.
const BackendSync Purpose = 43

// backendSyncBudget bounds both frames. A page holds at most BackendSyncPage
// items, so a page fits with room to spare.
const backendSyncBudget = 256 << 10

// BackendSyncPage is the most items one request may carry; the owner sends a
// larger set as several pages of one snapshot.
const BackendSyncPage = 128

// OnBackendSync serves BackendSync to cluster members.
func (t *Transport) OnBackendSync(handler func(context.Context, *Session, []byte) ([]byte, error)) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(BackendSync, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		digest := sha256.Sum256(f.Fields[0].Value)
		if !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		// Admit again with the peer's policy and features as of now.
		if err := s.Admit(f, BackendSync, false); err != nil {
			return err
		}
		reply, err := handler(ctx, s, f.Fields[0].Value)
		if err != nil {
			return ErrAdmission
		}
		if len(reply) > backendSyncBudget-64 {
			return ErrFrame
		}
		return WriteFrame(stream, Frame{Purpose: BackendSync, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: reply}, {Tag: 2, Required: true, Value: digest[:]}}})
	})
}

// CallBackendSync sends body to the peer and returns its reply JSON.
func (s *Session) CallBackendSync(ctx context.Context, body []byte) ([]byte, error) {
	if len(body) > backendSyncBudget-64 {
		return nil, ErrFrame
	}
	digest := sha256.Sum256(body)
	f := Frame{Purpose: BackendSync, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	reply, err := s.Call(ctx, f, CallOptions{Admit: true, CloseWrite: true, Echo: digest[:]})
	if err != nil {
		return nil, err
	}
	return reply.Fields[0].Value, nil
}
