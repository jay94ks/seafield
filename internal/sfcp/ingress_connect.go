// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"sync"

	"github.com/quic-go/quic-go"
)

// IngressConnect lets a gateway node's ingress reach one backend of an app
// slot it is placed for without being a member of the app network
// (devel/design placement-ingress 2b). The gateway asks the node that runs
// the task over one stream: kind 1 asks (tag 1 request JSON, tag 2 its
// SHA-256), kind 2 answers (tag 1 reply JSON, tag 2 the request digest).
// After an accepted answer the stream carries the backend connection's raw
// bytes both ways until either side ends. What the request may name, and
// whether this peer may ask for it, is the handler's judgment.
const IngressConnect Purpose = 28

// ingressConnectBudget bounds both frames: a few short fields.
const ingressConnectBudget = 4 << 10

// IngressConnectHandler judges one request. It returns the backend
// connection to splice (nil when the request is refused) and the reply JSON
// the gateway reads in both cases; a refusal's reply names the reason. An
// error aborts the stream without a reply.
type IngressConnectHandler func(ctx context.Context, s *Session, request []byte) (backend io.ReadWriteCloser, reply []byte, err error)

// OnIngressConnect serves IngressConnect to cluster members.
func (t *Transport) OnIngressConnect(handler IngressConnectHandler) error {
	if handler == nil {
		return ErrAdmission
	}
	return t.On(IngressConnect, func(ctx context.Context, s *Session, stream *quic.Stream, f Frame) error {
		if f.Kind != KindRequest {
			return ErrFrame
		}
		digest := sha256.Sum256(f.Fields[0].Value)
		if !bytes.Equal(digest[:], f.Fields[1].Value) {
			return ErrFrame
		}
		// Admit again, with the peer's policy as of now, before the handler
		// judges and dials anything: a request that fails admission never
		// reaches a backend.
		if err := s.Admit(f, IngressConnect, false); err != nil {
			return err
		}
		backend, reply, err := handler(ctx, s, f.Fields[0].Value)
		if err != nil {
			return ErrAdmission
		}
		if len(reply) > ingressConnectBudget-64 {
			if backend != nil {
				_ = backend.Close()
			}
			return ErrFrame
		}
		if err = WriteFrame(stream, Frame{Purpose: IngressConnect, Kind: KindResponse, Request: f.Request, Fields: []Field{{Tag: 1, Required: true, Value: reply}, {Tag: 2, Required: true, Value: digest[:]}}}); err != nil {
			if backend != nil {
				_ = backend.Close()
			}
			return err
		}
		if backend == nil {
			return nil
		}
		Splice(stream, backend)
		return nil
	})
}

// connectStream is the gateway's end of a backend connection. Close ends both
// halves, as closing a connection does: a QUIC stream's own Close ends only
// the sending half, and a stream whose receiving half was neither read to its
// end nor cancelled is kept for as long as the session lives.
type connectStream struct{ *quic.Stream }

func (c connectStream) Close() error {
	c.CancelRead(0)
	return c.Stream.Close()
}

// OpenIngressConnect asks the peer for one backend connection. It returns
// the stream the connection's bytes ride and the reply JSON; the stream is
// nil when the reply is a refusal the caller reads from the JSON, so the
// caller decides by parsing reply, never by the stream alone. A caller that
// gets a stream closes it.
func (s *Session) OpenIngressConnect(ctx context.Context, body []byte) (Stream, []byte, error) {
	if !s.Supports(IngressConnect, KindRequest) {
		return nil, nil, ErrUnsupported
	}
	digest := sha256.Sum256(body)
	request := Frame{Purpose: IngressConnect, Kind: KindRequest, Request: s.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: body}, {Tag: 2, Required: true, Value: digest[:]}}}
	if err := s.Admit(request, IngressConnect, false); err != nil {
		return nil, nil, err
	}
	stream, err := s.Open(ctx)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (Stream, []byte, error) {
		stream.CancelRead(1)
		stream.CancelWrite(1)
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { stream.CancelRead(1); stream.CancelWrite(1) })
	defer stop()
	b, err := codec.Encode(request)
	if err != nil {
		return fail(err)
	}
	if err = writeAll(stream, b); err != nil {
		return fail(err)
	}
	f, err := ReadFrame(stream, ingressConnectBudget)
	if err != nil {
		return fail(err)
	}
	if f.Purpose != IngressConnect || f.Kind != KindResponse || f.Request != request.Request || s.Admit(f, IngressConnect, false) != nil || !echoes(f, CallOptions{Echo: digest[:]}) {
		return fail(ErrAdmission)
	}
	return connectStream{stream}, f.Fields[0].Value, nil
}

// Splice copies both ways between a and b until each direction has ended,
// then closes both. A direction that ends cleanly closes the other side's
// write half when it can, so a half-closed request still gets its response.
func Splice(a, b io.ReadWriteCloser) {
	var wg sync.WaitGroup
	copyHalf := func(dst, src io.ReadWriteCloser) {
		defer wg.Done()
		_, err := io.Copy(dst, src)
		if err != nil {
			if c, ok := src.(interface{ CancelRead(quic.StreamErrorCode) }); ok {
				c.CancelRead(1)
			}
			_ = dst.Close()
			_ = src.Close()
			return
		}
		if c, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = c.CloseWrite()
			return
		}
		_ = dst.Close()
	}
	wg.Add(2)
	go copyHalf(a, b)
	go copyHalf(b, a)
	wg.Wait()
	_ = a.Close()
	_ = b.Close()
}
