// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/quic-go/quic-go"
)

// VPNLive is how an entrance tells an anchor candidate which users it holds
// live (sfvd saw their WireGuard handshake), so the candidate can send packets
// for a user that never speaks. It is a stream, not a datagram: a list can
// outgrow a datagram, and the sender must know whether it was taken.
//
// Kind 1 asks: tag 1 = app (32 bytes) followed by the entries, tag 2 its
// SHA-256. An entry is 12 bytes: the user's IPv4 address (4) and the time its
// handshake was seen (8, unix nanoseconds, big endian, the entrance's clock).
// The list replaces the sender's earlier one for that app; an empty list says
// no user is live. Kind 2 answers: tag 1 one byte, LiveTaken or LiveNotReady,
// tag 2 the request digest. A candidate that refuses (the sender is no
// entrance of the app) ends the call with an error. Nothing here keeps state.
const VPNLive Purpose = 48

// Live answers.
const (
	LiveTaken    uint8 = 1 // the list is the candidate's view now
	LiveNotReady uint8 = 2 // the candidate has not read the committed books yet: ask again
)

// MaxIngressVPNLive bounds the users of one list; LiveEntrySize is the size of
// one.
const (
	MaxIngressVPNLive = 1024
	LiveEntrySize     = 12
)

const vpnLiveBudget = 32 + LiveEntrySize*MaxIngressVPNLive + 128

// OnVPNLive serves VPNLive to cluster members. The handler judges the sender
// (s.Peer()) and the list; an error ends the call.
func (t *Transport) OnVPNLive(handler func(ctx context.Context, s *Session, app [32]byte, list []byte) (uint8, error)) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(VPNLive, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		body := f.Fields[0].Value
		digest := sha256.Sum256(body)
		if len(body) < 32 || (len(body)-32)%LiveEntrySize != 0 || len(body)-32 > LiveEntrySize*MaxIngressVPNLive || !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		if err := s.Admit(f, VPNLive, false); err != nil {
			return err
		}
		var app [32]byte
		copy(app[:], body[:32])
		answer, err := handler(ctx, s, app, body[32:])
		if err != nil {
			return ErrAdmission
		}
		return WriteFrame(stream, Frame{Purpose: VPNLive, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: []byte{answer}}, {Tag: 2, Required: true, Value: digest[:]}}})
	})
}

// CallVPNLive sends the list of users the entrance holds live for app to the
// peer and returns its answer.
func (s *Session) CallVPNLive(ctx context.Context, app [32]byte, list []byte) (uint8, error) {
	if len(list) > LiveEntrySize*MaxIngressVPNLive || len(list)%LiveEntrySize != 0 {
		return 0, ErrFrame
	}
	body := append(append(make([]byte, 0, 32+len(list)), app[:]...), list...)
	digest := sha256.Sum256(body)
	f := Frame{Purpose: VPNLive, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	reply, err := s.Call(ctx, f, CallOptions{Admit: true, CloseWrite: true, Echo: digest[:]})
	if err != nil {
		return 0, err
	}
	if len(reply.Fields[0].Value) != 1 {
		return 0, ErrFrame
	}
	return reply.Fields[0].Value[0], nil
}
