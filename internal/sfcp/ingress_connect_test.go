// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/jay94ks/seafield/internal/identity"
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
	var kept []weak.Pointer[quic.Stream]
	for i := range 100 {
		request := []byte(`{"x":"accept"}`)
		if i%2 == 1 {
			request = []byte(`{"x":"refuse"}`)
		}
		stream, _, err := session.OpenIngressConnect(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		kept = append(kept, weak.Make(stream.(connectStream).Stream))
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
func pipeBackend(t *testing.T) io.ReadWriteCloser {
	t.Helper()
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
	// The server ends a refused stream; reading it ends right away.
	if _, err = io.ReadAll(stream); err != nil {
		t.Fatalf("refused stream: %v", err)
	}
	_ = stream.Close()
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
