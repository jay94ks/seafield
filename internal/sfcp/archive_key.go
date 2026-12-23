// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/quic-go/quic-go"
)

// ArchiveKey: the leader, for an administrator it has authorized, asks the
// node that owns a volume archive either for what the administrator needs to
// give it the archive's data key (the package header's boxes and the node's seal
// key record), or hands it the data key sealed to the node's own seal key.
// Kind 1 asks (tag 1 request JSON, tag 2 its SHA-256), kind 2 answers (tag 1
// reply JSON, tag 2 the request digest). What a request means is the handler's
// judgment; nothing here keeps state and no key is in the clear.
const ArchiveKey Purpose = 47

// archiveKeyBudget bounds both frames: a header holds a few boxes and a
// seal key record, an answer a sealed key.
const archiveKeyBudget = 16 << 10

// OnArchiveKey serves ArchiveKey to cluster members.
func (t *Transport) OnArchiveKey(handler func(context.Context, *Session, []byte) ([]byte, error)) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(ArchiveKey, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		digest := sha256.Sum256(f.Fields[0].Value)
		if !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		// Admit again with the peer's policy and features as of now.
		if err := s.Admit(f, ArchiveKey, false); err != nil {
			return err
		}
		reply, err := handler(ctx, s, f.Fields[0].Value)
		if err != nil {
			return ErrAdmission
		}
		if len(reply) > archiveKeyBudget-64 {
			return ErrFrame
		}
		return WriteFrame(stream, Frame{Purpose: ArchiveKey, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: reply}, {Tag: 2, Required: true, Value: digest[:]}}})
	})
}

// CallArchiveKey sends body to the peer and returns its reply JSON.
func (s *Session) CallArchiveKey(ctx context.Context, body []byte) ([]byte, error) {
	if len(body) > archiveKeyBudget-64 {
		return nil, ErrFrame
	}
	digest := sha256.Sum256(body)
	f := Frame{Purpose: ArchiveKey, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	reply, err := s.Call(ctx, f, CallOptions{Admit: true, CloseWrite: true, Echo: digest[:]})
	if err != nil {
		return nil, err
	}
	return reply.Fields[0].Value, nil
}
