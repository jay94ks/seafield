// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/quic-go/quic-go"
)

// AdoptCheck asks a node what it finds of an old cluster's resource and gets
// the node's signed answer: kind 1 asks (tag 1 request JSON, tag 2 its
// SHA-256), kind 2 answers (tag 1 reply JSON, tag 2 the request digest). The
// node only looks (read only) and signs what it saw; the leader hands the
// answer to the importer, who carries it in its signed adopt operation. What
// the request means is the handler's judgment; nothing here keeps state.
const AdoptCheck Purpose = 44

// adoptCheckBudget bounds both frames: a request names one volume and a
// check is a few hundred bytes.
const adoptCheckBudget = 16 << 10

// OnAdoptCheck serves AdoptCheck to cluster members.
func (t *Transport) OnAdoptCheck(handler func(context.Context, *Session, []byte) ([]byte, error)) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(AdoptCheck, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		digest := sha256.Sum256(f.Fields[0].Value)
		if !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		// Admit again with the peer's policy and features as of now.
		if err := s.Admit(f, AdoptCheck, false); err != nil {
			return err
		}
		reply, err := handler(ctx, s, f.Fields[0].Value)
		if err != nil {
			return ErrAdmission
		}
		if len(reply) > adoptCheckBudget-64 {
			return ErrFrame
		}
		return WriteFrame(stream, Frame{Purpose: AdoptCheck, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: reply}, {Tag: 2, Required: true, Value: digest[:]}}})
	})
}

// CallAdoptCheck sends body to the peer and returns its reply JSON.
func (s *Session) CallAdoptCheck(ctx context.Context, body []byte) ([]byte, error) {
	if len(body) > adoptCheckBudget-64 {
		return nil, ErrFrame
	}
	digest := sha256.Sum256(body)
	f := Frame{Purpose: AdoptCheck, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	reply, err := s.Call(ctx, f, CallOptions{Admit: true, CloseWrite: true, Echo: digest[:]})
	if err != nil {
		return nil, err
	}
	return reply.Fields[0].Value, nil
}
