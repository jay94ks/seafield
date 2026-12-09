// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/quic-go/quic-go"
)

// NodeKey answers one member's question about the node key the serving node
// holds (devel/design/node-key.md, tech lead 2026-12-02 21:59 KST): whether
// it has put the line, its fingerprint and expiry. Putting and removing the
// key are the node's own work from its committed view; this purpose only
// reports. Kind 1 asks (tag 1 request JSON, tag 2 its SHA-256), kind 2
// answers (tag 1 reply JSON, tag 2 the request digest).
const NodeKey Purpose = 27

// nodeKeyBudget bounds both frames: the reply is a few short fields.
const nodeKeyBudget = 4 << 10

// OnNodeKey serves NodeKey to cluster members.
func (t *Transport) OnNodeKey(handler func(context.Context, *Session, []byte) ([]byte, error)) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(NodeKey, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		digest := sha256.Sum256(f.Fields[0].Value)
		if !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		reply, err := handler(ctx, s, f.Fields[0].Value)
		if err != nil {
			return ErrAdmission
		}
		if len(reply) > nodeKeyBudget-64 {
			return ErrFrame
		}
		if err = s.Admit(f, NodeKey, false); err != nil {
			return err
		}
		return WriteFrame(stream, Frame{Purpose: NodeKey, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: reply}, {Tag: 2, Required: true, Value: digest[:]}}})
	})
}

// CallNodeKey asks the peer and returns its reply JSON.
func (s *Session) CallNodeKey(ctx context.Context, body []byte) ([]byte, error) {
	digest := sha256.Sum256(body)
	f := Frame{Purpose: NodeKey, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	reply, err := s.Call(ctx, f, CallOptions{Admit: true, CloseWrite: true, Echo: digest[:]})
	if err != nil {
		return nil, err
	}
	return reply.Fields[0].Value, nil
}
