// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"io"
	"math/rand"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func echoIngress(tr *Transport) error {
	return tr.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
		return pipeBackend(nil), []byte(`{}`), nil
	})
}

// exchangeAll sends data through n echoing connections, calling meanwhile
// until all of it came back, and compares.
func exchangeAll(t *testing.T, streams []Stream, size int, meanwhile func()) {
	t.Helper()
	var wg sync.WaitGroup
	for i, stream := range streams {
		want := make([]byte, size)
		rand.New(rand.NewSource(int64(i))).Read(want)
		for j := range want {
			want[j] = 'A' + want[j]%26 // the backend upper-cases
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			for rest := want; len(rest) > 0; {
				n := min(len(rest), 8<<10)
				if _, err := stream.Write(rest[:n]); err != nil {
					t.Error(i, "write:", err)
					return
				}
				rest = rest[n:]
			}
		}()
		go func() {
			defer wg.Done()
			got := make([]byte, len(want))
			if n, err := io.ReadFull(stream, got); err != nil || !bytes.Equal(got, want) {
				t.Error(i, "read:", n, err)
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	deadline := time.After(90 * time.Second)
	for {
		select {
		case <-done:
			return
		case <-deadline:
			t.Fatal("the exchange did not end")
		case <-time.After(5 * time.Millisecond):
			meanwhile()
		}
	}
}

func openStreams(t *testing.T, s *Session, n int) []Stream {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var streams []Stream
	for range n {
		stream, _, err := s.OpenIngressConnect(ctx, []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.Close() })
		streams = append(streams, stream)
	}
	return streams
}

// The connection between the nodes breaks again and again while data is on
// the way: every byte still arrives once, and a new request is served.
func TestIngressConnectionsResumeAfterTheNodeConnectionBreaks(t *testing.T) {
	session, _ := checkerProbeWirePair(t, echoIngress)
	streams := openStreams(t, session, 6)
	path := session.dialedPath()
	breaks, last := 0, time.Now()
	exchangeAll(t, streams, 8<<20, func() {
		now := path.current()
		if breaks < 4 && time.Since(last) > 20*time.Millisecond && now.live() {
			breaks, last = breaks+1, time.Now()
			_ = now.conn.CloseWithError(0, "test")
		}
	})
	t.Log("breaks:", breaks)
	if breaks < 2 {
		t.Fatal("broken only", breaks, "times")
	}
	if session.dialedPath() != path {
		t.Fatal("the path was replaced")
	}
	exchangeAll(t, openStreams(t, path.current(), 1), 1<<10, func() {})
}

// A peer that does not come back ends the connections with a reason, and one
// that restarted, which has nothing of them, ends them at once.
func TestIngressConnectionsEndWithoutThePeer(t *testing.T) {
	for _, restart := range []bool{false, true} {
		resume := pathResume
		if !restart {
			pathResume = 2 * time.Second
		}
		session, server := checkerProbeWirePair(t, echoIngress)
		streams := openStreams(t, session, 3)
		exchangeAll(t, streams[:1], 1<<10, func() {})
		address, self, lookup := server.Addr().String(), server.self, server.lookup
		started := time.Now()
		if err := server.Close(); err != nil {
			t.Fatal(err)
		}
		if restart {
			again, err := NewTransport(self, [32]byte{94}, lookup)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = again.Close() })
			if err = echoIngress(again); err != nil {
				t.Fatal(err)
			}
			if err = again.Listen(address); err != nil {
				t.Fatal(err)
			}
		}
		for _, stream := range streams[1:] {
			if _, err := stream.Read(make([]byte, 1)); err == nil {
				t.Fatal("still open")
			}
		}
		t.Logf("restart=%v: ended after %v", restart, time.Since(started))
		if restart && time.Since(started) > 15*time.Second {
			t.Fatal("waited for a peer that had nothing")
		}
		pathResume = resume
	}
}

// udpRelay forwards datagrams to a node until it is cut.
type udpRelay struct {
	cut atomic.Bool
	// delay holds each datagram from the far side back.
	delay atomic.Int64
	front net.PacketConn
}

func newUDPRelay(t *testing.T, to string) *udpRelay {
	t.Helper()
	front, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &udpRelay{front: front}
	var mu sync.Mutex
	backs := map[string]net.Conn{}
	t.Cleanup(func() {
		_ = front.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, b := range backs {
			_ = b.Close()
		}
	})
	go func() {
		buffer := make([]byte, 64<<10)
		for {
			n, from, err := front.ReadFrom(buffer)
			if err != nil {
				return
			}
			if r.cut.Load() {
				continue
			}
			mu.Lock()
			back := backs[from.String()]
			if back == nil {
				if back, err = net.Dial("udp", to); err != nil {
					mu.Unlock()
					continue
				}
				backs[from.String()] = back
				go func() {
					buffer := make([]byte, 64<<10)
					for {
						n, err := back.Read(buffer)
						if err != nil {
							return
						}
						if d := time.Duration(r.delay.Load()); d > 0 {
							held := bytes.Clone(buffer[:n])
							time.AfterFunc(d, func() { _, _ = front.WriteTo(held, from) })
						} else if !r.cut.Load() {
							_, _ = front.WriteTo(buffer[:n], from)
						}
					}
				}()
			}
			mu.Unlock()
			_, _ = back.Write(buffer[:n])
		}
	}()
	return r
}

// With the direct path cut, the connections go on through a relay.
func TestIngressConnectionsResumeThroughARelay(t *testing.T) {
	n := newThreeNodes(t)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	n.setTunnel(true)
	if err := echoIngress(n.b); err != nil {
		t.Fatal(err)
	}
	direct := newUDPRelay(t, n.b.Addr().String())
	n.setEndpoint(n.pb.Key, direct.front.LocalAddr().String())
	n.pb.Endpoint = direct.front.LocalAddr().String()
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := n.a.Dial(ctx, n.pb)
	if err != nil {
		t.Fatal(err)
	}
	if session.via != "" {
		t.Fatal("not direct", session.via)
	}
	streams := openStreams(t, session, 4)
	path := session.dialedPath()
	cut := false
	exchangeAll(t, streams, 4<<20, func() {
		if !cut {
			cut = true
			direct.cut.Store(true)
			_ = session.conn.CloseWithError(0, "test")
		}
	})
	if now := path.current(); now.via == "" || session.dialedPath() != path {
		t.Fatal("the path did not go through the relay")
	}
}

// trackedBackend counts the backend connections still open.
type trackedBackend struct {
	io.ReadWriteCloser
	open *atomic.Int64
	once sync.Once
}

func (b *trackedBackend) Close() error {
	b.once.Do(func() { b.open.Add(-1) })
	return b.ReadWriteCloser.Close()
}

// A gateway that is gone for good costs the owner nothing: after pathKept it
// closes the backend connections and gives their memory back.
func TestOwnerClosesBackendsOfAGatewayThatIsGone(t *testing.T) {
	kept := pathKept
	pathKept = time.Second
	t.Cleanup(func() { pathKept = kept })
	var open atomic.Int64
	var owner *Transport
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		owner = server
		return server.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
			open.Add(1)
			return &trackedBackend{ReadWriteCloser: pipeBackend(nil), open: &open}, []byte(`{}`), nil
		})
	})
	gateway := session.transport
	exchangeAll(t, openStreams(t, session, 3), 1<<20, func() {})
	// Unread data holds memory on both nodes.
	held := openStreams(t, session, 3)
	for _, stream := range held {
		go func() { _, _ = stream.Write(make([]byte, 1<<20)) }()
	}
	time.Sleep(200 * time.Millisecond)
	if err := gateway.Close(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		left, used, spent := open.Load(), owner.forwarding.memory().Used(), gateway.forwarding.memory().Used()
		if left == 0 && used == 0 && spent == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("left: %d backends, %d bytes on the owner, %d on the gateway", left, used, spent)
		}
	}
}

// A resumed path judges every connection again, and ends only the refused one.
func TestResumeJudgesEveryConnectionAgain(t *testing.T) {
	var refuse atomic.Bool
	session, _ := checkerProbeWirePair(t, func(server *Transport) error {
		server.OnIngressRecheck(func(_ *Session, request []byte) string {
			if refuse.Load() && string(request) == `{"b":2}` {
				return "not-placed"
			}
			return ""
		})
		return echoIngress(server)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var streams []Stream
	for _, request := range []string{`{"b":1}`, `{"b":2}`} {
		stream, _, err := session.OpenIngressConnect(ctx, []byte(request))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stream.Close() })
		streams = append(streams, stream)
	}
	exchangeAll(t, streams, 1<<10, func() {})
	refuse.Store(true)
	_ = session.conn.CloseWithError(0, "test")
	if _, err := streams[1].Read(make([]byte, 1)); err == nil {
		t.Fatal("the refused connection stayed open")
	}
	exchangeAll(t, streams[:1], 1<<10, func() {})
}

// A gateway that comes back as a new process has its earlier paths ended at
// once.
func TestRestartedGatewayEndsItsEarlierPaths(t *testing.T) {
	var open atomic.Int64
	session, owner := checkerProbeWirePair(t, func(server *Transport) error {
		return server.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
			open.Add(1)
			return &trackedBackend{ReadWriteCloser: pipeBackend(nil), open: &open}, []byte(`{}`), nil
		})
	})
	gateway, peer := session.transport, session.peer
	peer.Endpoint = owner.Addr().String()
	exchangeAll(t, openStreams(t, session, 3), 1<<10, func() {})
	if err := gateway.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := NewTransport(gateway.self, [32]byte{94}, gateway.lookup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	next, err := again.Dial(ctx, peer)
	if err != nil {
		t.Fatal(err)
	}
	exchangeAll(t, openStreams(t, next, 1), 1<<10, func() {})
	for deadline := time.Now().Add(5 * time.Second); open.Load() != 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("backends open:", open.Load())
		}
	}
}

// A peer at its limit of paths gets a new one in place of the oldest that has
// no streams.
func TestPathLimitEndsTheOldestPathWithoutStreams(t *testing.T) {
	n := &Transport{}
	s := &Session{peer: Peer{ID: "gateway"}, transport: n}
	var paths []*inboundPath
	get := func(number uint64) *inboundPath {
		return n.inboundPath(inboundKey{number: number}, true, s, Frame{}, nil)
	}
	for i := range pathsPerPeer {
		paths = append(paths, get(uint64(i+1)))
	}
	if get(100) != nil {
		t.Fatal("made a path past the limit while all may still have streams")
	}
	paths[3].lost.Store(true)
	paths[5].lost.Store(true)
	if get(101) == nil {
		t.Fatal("refused")
	}
	<-paths[3].path.Done()
	select {
	case <-paths[5].path.Done():
		t.Fatal("ended a newer one")
	default:
	}
}
