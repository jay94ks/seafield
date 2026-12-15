// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/quic-go/quic-go"
)

// NodeDirs answers one member's question about the sub-directory names of a
// directory of the serving node (the web's folder picker). Kind 1 asks (tag 1
// request JSON, tag 2 its SHA-256), kind 2 answers (tag 1 reply JSON, tag 2
// the request digest). Nothing is written or kept; the handler judges which
// paths may be listed.
const NodeDirs Purpose = 42

// nodeDirsBudget bounds both frames: a page is at most 64 short names.
const nodeDirsBudget = 64 << 10

// OnNodeDirs serves NodeDirs to cluster members.
func (t *Transport) OnNodeDirs(handler func(context.Context, *Session, []byte) ([]byte, error)) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(NodeDirs, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		digest := sha256.Sum256(f.Fields[0].Value)
		if !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		// Admit again with the peer's policy and features as of now.
		if err := s.Admit(f, NodeDirs, false); err != nil {
			return err
		}
		reply, err := handler(ctx, s, f.Fields[0].Value)
		if err != nil {
			return ErrAdmission
		}
		if len(reply) > nodeDirsBudget-64 {
			return ErrFrame
		}
		return WriteFrame(stream, Frame{Purpose: NodeDirs, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: reply}, {Tag: 2, Required: true, Value: digest[:]}}})
	})
}

// CallNodeDirs asks the peer and returns its reply JSON.
func (s *Session) CallNodeDirs(ctx context.Context, body []byte) ([]byte, error) {
	digest := sha256.Sum256(body)
	f := Frame{Purpose: NodeDirs, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	reply, err := s.Call(ctx, f, CallOptions{Admit: true, CloseWrite: true, Echo: digest[:]})
	if err != nil {
		return nil, err
	}
	return reply.Fields[0].Value, nil
}
