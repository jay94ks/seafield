// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/quic-go/quic-go"
)

// VPNKey is how a voter asks the node that serves a VPN entrance to start,
// look at or cancel the command of its sfvd server key (kind 1 asks: tag 1
// request JSON, tag 2 its SHA-256; kind 2 answers: tag 1 reply JSON, tag 2 the
// request digest). The request lives in that node's memory only; the leader
// asks on behalf of an administrator it has already authorized, and what the
// request means is the handler's judgment. Nothing here keeps state.
const VPNKey Purpose = 45

// vpnKeyBudget bounds both frames: a request names a node and an id.
const vpnKeyBudget = 16 << 10

// OnVPNKey serves VPNKey to cluster members.
func (t *Transport) OnVPNKey(handler func(context.Context, *Session, []byte) ([]byte, error)) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(VPNKey, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		digest := sha256.Sum256(f.Fields[0].Value)
		if !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		// Admit again with the peer's policy and features as of now.
		if err := s.Admit(f, VPNKey, false); err != nil {
			return err
		}
		reply, err := handler(ctx, s, f.Fields[0].Value)
		if err != nil {
			return ErrAdmission
		}
		if len(reply) > vpnKeyBudget-64 {
			return ErrFrame
		}
		return WriteFrame(stream, Frame{Purpose: VPNKey, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: reply}, {Tag: 2, Required: true, Value: digest[:]}}})
	})
}

// CallVPNKey sends body to the peer and returns its reply JSON.
func (s *Session) CallVPNKey(ctx context.Context, body []byte) ([]byte, error) {
	if len(body) > vpnKeyBudget-64 {
		return nil, ErrFrame
	}
	digest := sha256.Sum256(body)
	f := Frame{Purpose: VPNKey, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	reply, err := s.Call(ctx, f, CallOptions{Admit: true, CloseWrite: true, Echo: digest[:]})
	if err != nil {
		return nil, err
	}
	return reply.Fields[0].Value, nil
}
