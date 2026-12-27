// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/quic-go/quic-go"
)

// NodeEngine answers one member's question about the serving node's container
// engine (its screen). Kind 1 asks (tag 1 request JSON, tag 2 its SHA-256),
// kind 2 answers (tag 1 reply JSON, tag 2 the request digest). Nothing is
// written or kept.
const NodeEngine Purpose = 50

// nodeEngineBudget bounds both frames: a report holds at most 200 containers.
const nodeEngineBudget = 128 << 10

// OnNodeEngine serves NodeEngine to cluster members.
func (t *Transport) OnNodeEngine(handler func(context.Context, *Session, []byte) ([]byte, error)) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(NodeEngine, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		digest := sha256.Sum256(f.Fields[0].Value)
		if !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		// Admit again with the peer's policy and features as of now.
		if err := s.Admit(f, NodeEngine, false); err != nil {
			return err
		}
		reply, err := handler(ctx, s, f.Fields[0].Value)
		if err != nil {
			return ErrAdmission
		}
		if len(reply) > nodeEngineBudget-64 {
			return ErrFrame
		}
		return WriteFrame(stream, Frame{Purpose: NodeEngine, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: reply}, {Tag: 2, Required: true, Value: digest[:]}}})
	})
}

// CallNodeEngine asks the peer and returns its reply JSON.
func (s *Session) CallNodeEngine(ctx context.Context, body []byte) ([]byte, error) {
	digest := sha256.Sum256(body)
	f := Frame{Purpose: NodeEngine, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	reply, err := s.Call(ctx, f, CallOptions{Admit: true, CloseWrite: true, Echo: digest[:]})
	if err != nil {
		return nil, err
	}
	return reply.Fields[0].Value, nil
}
