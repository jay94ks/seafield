// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp/forward"
	"github.com/quic-go/quic-go"
)

// A gateway closes a backend connection without reading to its end (a health
// check, a finished response). Nothing of it may stay with the session.
func TestIngressConnectCloseKeepsNoStream(t *testing.T) {
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(_ context.Context, _ *Session, request []byte) (io.ReadWriteCloser, []byte, error) {
			if string(request) == `{"x":"refuse"}` {
				return nil, []byte(`{"Code":"denied"}`), nil
			}
			return pipeBackend(t), []byte(`{"Code":""}`), nil
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var kept []weak.Pointer[forward.Conn]
	for i := range 100 {
		request := []byte(`{"x":"accept"}`)
		if i%2 == 1 {
			request = []byte(`{"x":"refuse"}`)
		}
		stream, _, err := session.OpenIngressConnect(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 1 {
			if stream != nil {
				t.Fatal("a refused request gave a connection")
			}
			continue
		}
		kept = append(kept, weak.Make(stream.(forwardConn).Conn))
		if i%2 == 0 {
			if _, err := stream.Write([]byte("ping")); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(stream, make([]byte, 4)); err != nil {
				t.Fatal(err)
			}
		}
		_ = stream.Close()
	}
	left := len(kept)
	for deadline := time.Now().Add(10 * time.Second); left != 0 && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		runtime.GC()
		left = 0
		for _, w := range kept {
			if w.Value() != nil {
				left++
			}
		}
	}
	if left != 0 {
		t.Fatalf("%d of %d closed connections are still held by the session", left, len(kept))
	}
}

// pipeBackend is the owner's side of a backend connection: it echoes what
// it reads, upper-cased by one byte, so the test sees both directions.
func pipeBackend(*testing.T) io.ReadWriteCloser {
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		buf := make([]byte, 32<<10)
		for {
			n, err := b.Read(buf)
			if n > 0 {
				out := bytes.ToUpper(buf[:n])
				if _, werr := b.Write(out); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return a
}

func TestIngressConnectSplicesAnAcceptedRequestBothWays(t *testing.T) {
	asked := make(chan []byte, 1)
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(_ context.Context, _ *Session, request []byte) (io.ReadWriteCloser, []byte, error) {
			asked <- append([]byte(nil), request...)
			return pipeBackend(t), []byte(`{"Code":""}`), nil
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, reply, err := session.OpenIngressConnect(ctx, []byte(`{"Backend":"b1"}`))
	if err != nil || stream == nil || string(reply) != `{"Code":""}` {
		t.Fatalf("open: %v %q", err, reply)
	}
	defer stream.Close()
	if got := <-asked; string(got) != `{"Backend":"b1"}` {
		t.Fatalf("handler saw %q", got)
	}
	want := bytes.Repeat([]byte("abc"), 20000)
	go func() { _, _ = stream.Write(want) }()
	got := make([]byte, len(want))
	if _, err = io.ReadFull(stream, got); err != nil || !bytes.Equal(got, bytes.ToUpper(want)) {
		t.Fatalf("splice: %v", err)
	}
}

func TestIngressConnectRefusalReplyHasNoStreamAndAnErrorEndsWithoutReply(t *testing.T) {
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(_ context.Context, _ *Session, request []byte) (io.ReadWriteCloser, []byte, error) {
			switch string(request) {
			case `{"x":"refuse"}`:
				return nil, []byte(`{"Code":"not-placed"}`), nil
			case `{"x":"huge"}`:
				return pipeBackend(t), bytes.Repeat([]byte("r"), ingressConnectBudget), nil
			}
			return nil, nil, errors.New("aborted")
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, reply, err := session.OpenIngressConnect(ctx, []byte(`{"x":"refuse"}`))
	if err != nil || string(reply) != `{"Code":"not-placed"}` {
		t.Fatalf("refusal: %v %q", err, reply)
	}
	if stream != nil {
		t.Fatal("a refused request gave a connection")
	}
	if s, _, err := session.OpenIngressConnect(ctx, []byte(`{"x":"abort"}`)); err == nil || s != nil {
		t.Fatalf("error without reply: %v", err)
	}
	if s, _, err := session.OpenIngressConnect(ctx, []byte(`{"x":"huge"}`)); err == nil || s != nil {
		t.Fatalf("oversized reply: %v", err)
	}
}

func TestIngressConnectNeedsTheFeatureBothEndsAnnounce(t *testing.T) {
	need := needsOf(IngressConnect, KindRequest)
	if len(need) != 1 {
		t.Fatalf("needs = %v", need)
	}
}

// A request whose sender is no longer a member is refused before the
// handler runs, so nothing is dialed for it.
func TestIngressConnectNeverReachesTheHandlerWithoutAdmission(t *testing.T) {
	a, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clear(a.Private); clear(b.Private) })
	var revoked atomic.Bool
	clientSees := map[Identity]Peer{
		Identity(a.Public): {ID: "gateway", Policy: Policy{Key: Identity(a.Public), Member: true, Respond: true}},
		Identity(b.Public): {ID: "owner", Policy: Policy{Key: Identity(b.Public), Member: true, Respond: true}},
	}
	serverLookup := func(key Identity) (Peer, bool) {
		p, ok := clientSees[key]
		if ok && key == Identity(a.Public) && revoked.Load() {
			p.Policy.Member = false
		}
		return p, ok
	}
	clientLookup := func(key Identity) (Peer, bool) { p, ok := clientSees[key]; return p, ok }
	var called atomic.Int64
	server, err := NewTransport(b, [32]byte{95}, serverLookup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	if err = server.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
		called.Add(1)
		return nil, []byte(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = server.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	client, err := NewTransport(a, [32]byte{95}, clientLookup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	peer := clientSees[Identity(b.Public)]
	peer.Endpoint = server.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := client.Dial(ctx, peer)
	if err != nil {
		t.Fatal(err)
	}
	if _, reply, err := session.OpenIngressConnect(ctx, []byte(`{"a":1}`)); err != nil || string(reply) != `{}` || called.Load() != 1 {
		t.Fatalf("member request: %v %q calls=%d", err, reply, called.Load())
	}
	revoked.Store(true)
	if s, _, err := session.OpenIngressConnect(ctx, []byte(`{"a":2}`)); err == nil || s != nil {
		t.Fatalf("revoked member was served: %v", err)
	}
	if called.Load() != 1 {
		t.Fatalf("the handler ran for a request that failed admission (%d calls)", called.Load())
	}
}

// The time limits of opening a backend connection end with the opening: a
// long response (an event stream, a big download) outlives both the
// gateway's dial timeout and the owner's limit for reading the request.
func TestIngressConnectOutlivesItsOpening(t *testing.T) {
	limit := streamRequestTimeout
	streamRequestTimeout = 400 * time.Millisecond
	t.Cleanup(func() { streamRequestTimeout = limit })
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(_ context.Context, _ *Session, _ []byte) (io.ReadWriteCloser, []byte, error) {
			return pipeBackend(t), []byte(`{"Code":""}`), nil
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	stream, _, err := session.OpenIngressConnect(ctx, []byte(`{"x":"accept"}`))
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for i := range 4 {
		time.Sleep(250 * time.Millisecond)
		if _, err := stream.Write([]byte("tick")); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		if _, err := io.ReadFull(stream, make([]byte, 4)); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
}

// Backend connections held open for long leave room for the other requests
// between the two nodes, which share the session.
func TestHeldIngressConnectsLeaveRoomForOtherRequests(t *testing.T) {
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(_ context.Context, _ *Session, _ []byte) (io.ReadWriteCloser, []byte, error) {
			return pipeBackend(t), []byte(`{"Code":""}`), nil
		})
	})
	for i := range 200 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		stream, _, err := session.OpenIngressConnect(ctx, []byte(`{"x":"accept"}`))
		cancel()
		if err != nil {
			t.Fatalf("connection %d: %v", i, err)
		}
		defer stream.Close()
	}
}

// A session has room for what every purpose lets one peer hold, so no
// purpose waits for a stream behind another, and the connection window covers
// all of them from the start. A new purpose changes the sum, and the number in
// the protocol document with it.
func TestConnectionWindowCoversEveryStream(t *testing.T) {
	c := quicConfig()
	room := int64(topicStreams)
	for _, s := range purposes {
		if s.shape == ShapeDatagram || s.unlimited {
			continue
		}
		room += int64(max(s.perPeer, 0))
		if s.perPeer == 0 {
			room += int64(s.limit)
		}
	}
	if c.MaxIncomingStreams <= room {
		t.Fatalf("room for %d streams, the purposes take %d", c.MaxIncomingStreams, room)
	}
	all := uint64(c.MaxIncomingStreams) * c.InitialStreamReceiveWindow
	if c.InitialConnectionReceiveWindow < all || c.MaxConnectionReceiveWindow < all {
		t.Fatalf("stream window %d..%d, connection window %d..%d, all streams %d", c.InitialStreamReceiveWindow, c.MaxStreamReceiveWindow, c.InitialConnectionReceiveWindow, c.MaxConnectionReceiveWindow, all)
	}
	doc, err := os.ReadFile("../../docs/protocol/sfcp/04-sessions.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%d개", c.MaxIncomingStreams); !strings.Contains(string(doc), want) {
		t.Fatalf("04-sessions.md does not state %s streams per session", want)
	}
}

// Every stream the other purposes and the topics may hold leaves the Raft
// share free.
func TestHeldStreamsLeaveRoomForRaft(t *testing.T) {
	var arrived atomic.Int64
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		if err := server.On(Topic, func(ctx context.Context, _ *Session, _ *quic.Stream, _ Frame) error {
			arrived.Add(1)
			<-ctx.Done()
			return nil
		}); err != nil {
			return err
		}
		return server.On(Raft, func(_ context.Context, _ *Session, stream *quic.Stream, f Frame) error {
			return WriteFrame(stream, f)
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	held := incomingStreams() - int64(purposes[Raft].perPeer) - 1
	for i := range held {
		stream, err := session.Open(ctx)
		if err == nil {
			err = WriteFrame(stream, Frame{Purpose: Topic, Kind: KindRequest, Request: session.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: []byte("held")}}})
		}
		if err != nil {
			t.Fatalf("stream %d of %d: %v", i, held, err)
		}
		// In step with the peer, which reads only so many openings at once.
		for arrived.Load() <= i {
			select {
			case <-ctx.Done():
				t.Fatalf("stream %d of %d did not arrive", i, held)
			case <-time.After(time.Millisecond):
			}
		}
	}
	stream, err := session.Open(ctx)
	if err != nil {
		t.Fatal("no stream for Raft:", err)
	}
	defer stream.Close()
	f := Frame{Purpose: Raft, Kind: 1, Request: session.transport.NextRequest(), Fields: []Field{{Tag: 1, Required: true, Value: []byte("rpc")}}}
	if err = WriteFrame(stream, f); err != nil {
		t.Fatal(err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	reply, err := ReadFrame(stream, MaxBody)
	if err != nil || reply.Request != f.Request {
		t.Fatal("Raft call behind held streams:", err)
	}
}

// A node's memory bound caps what unread data may take at an eighth of it.
func TestMemoryBoundCapsUnreadData(t *testing.T) {
	for bound, want := range map[uint64]int64{512 << 20: 64 << 20, 64 << 20: minForwardMemory} {
		n := &Transport{}
		n.SetMemoryBound(bound)
		b := n.forwarding.memory()
		if got := b.Limit(); got != want {
			t.Fatalf("bound %d: %d, want %d", bound, got, want)
		}
	}
}

// A lost path is not opened again at once, and is opened again after a while.
func TestIngressPathIsReopenedAfterAWhile(t *testing.T) {
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
			return pipeBackend(t), []byte(`{}`), nil
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	open := func() error {
		stream, _, err := session.OpenIngressConnect(ctx, []byte(`{}`))
		if err == nil {
			_ = stream.Close()
		}
		return err
	}
	if err := open(); err != nil {
		t.Fatal(err)
	}
	_ = session.dialedPath().path.Close()
	if err := open(); !errors.Is(err, errPathLost) {
		t.Fatal(err)
	}
	time.Sleep(pathRetry)
	if err := open(); err != nil {
		t.Fatal(err)
	}
}

// A connection that turns out to stay open goes to the realtime streams, with
// no byte lost on the way, and there are no more of those than the limit.
func TestRealtimeConnectionsUseTheirOwnStreams(t *testing.T) {
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
			return pipeBackend(t), []byte(`{}`), nil
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	want := bytes.Repeat([]byte("realtime"), 8<<10)
	exchange := func(stream Stream) {
		t.Helper()
		sent := make(chan error, 1)
		go func() { _, err := stream.Write(want); sent <- err }()
		got := make([]byte, len(want))
		if _, err := io.ReadFull(stream, got); err != nil || !bytes.Equal(got, bytes.ToUpper(want)) {
			t.Fatal("echo:", err)
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
	}
	for range 4 * connectionsPerStream {
		stream, _, err := session.OpenIngressConnect(ctx, []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.Close() })
		exchange(stream)
		stream.(forwardConn).SetRealtime()
		exchange(stream)
		stream.(forwardConn).SetOrdinary()
		exchange(stream)
		stream.(forwardConn).SetRealtime()
		exchange(stream)
	}
	path := session.dialedPath().path
	for deadline := time.Now().Add(5 * time.Second); path.Crowded(forward.Realtime, 0, defaultRealtimeStreams); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the second realtime stream was not opened")
		}
	}
	if !path.Crowded(forward.Realtime, 0, defaultRealtimeStreams+1) {
		t.Fatal("more realtime streams than the limit")
	}
}

// A backend that breaks off in the middle of an answer is reported to the
// gateway as an error, not as the end of the answer.
func TestABrokenBackendResetsTheConnection(t *testing.T) {
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return nil, nil, err
			}
			// The listener stays until the connection is accepted: closing it
			// earlier resets a connection still in its backlog.
			go func() {
				c, err := listener.Accept()
				_ = listener.Close()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte("half an answ"))
				_, _ = c.Read(make([]byte, 1))
				_ = c.(*net.TCPConn).SetLinger(0)
				_ = c.Close()
			}()
			backend, err := net.Dial("tcp", listener.Addr().String())
			return backend, []byte(`{}`), err
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stream, _, err := session.OpenIngressConnect(ctx, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err = io.ReadFull(stream, make([]byte, len("half an answ"))); err != nil {
		t.Fatal(err)
	}
	if _, err = stream.Write([]byte("!")); err != nil {
		t.Fatal(err)
	}
	if _, err = stream.Read(make([]byte, 1)); !errors.Is(err, forward.ErrReset) {
		t.Fatal("a broken answer ended with:", err)
	}
}

// Many connections that reopen together after a lost path all get through.
func TestManyConnectionsReopenTogether(t *testing.T) {
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
			return pipeBackend(t), []byte(`{}`), nil
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for round := range 2 {
		if round == 1 {
			_ = session.dialedPath().path.Close()
			time.Sleep(pathRetry)
		}
		results := make(chan error, 500)
		for range cap(results) {
			go func() {
				stream, _, err := session.OpenIngressConnect(ctx, []byte(`{}`))
				if err == nil {
					_, err = stream.Write([]byte("x"))
					if err == nil {
						_, err = io.ReadFull(stream, make([]byte, 1))
					}
					_ = stream.Close()
				}
				results <- err
			}()
		}
		for range cap(results) {
			if err := <-results; err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
	}
}

// dialedPath is the ingress path the session's node opened to its peer.
func (s *Session) dialedPath() *outboundPath {
	s.transport.forwarding.mu.Lock()
	defer s.transport.forwarding.mu.Unlock()
	return s.transport.forwarding.dialed[s.peer.Key]
}
