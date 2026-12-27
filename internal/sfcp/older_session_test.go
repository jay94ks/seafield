// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/identity"
	quic "github.com/quic-go/quic-go"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowRelay forwards datagrams to a node; the answers can be held back or cut.
type slowRelay struct {
	cut   atomic.Bool
	delay atomic.Int64
	front net.PacketConn
}

func newSlowRelay(t *testing.T, to string) *slowRelay {
	t.Helper()
	front, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &slowRelay{front: front}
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

// relayedPair is node a reaching node b through a relay, both listening.
func relayedPair(t *testing.T) (a, b *Transport, relay *slowRelay, toA, toB Peer) {
	t.Helper()
	var ids [2]*identity.Identity
	for i := range ids {
		id, err := identity.Create(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}
	var mu sync.RWMutex
	peers := map[Identity]Peer{}
	for i, name := range []string{"node-a", "node-b"} {
		k := Identity(ids[i].Public)
		peers[k] = Peer{ID: name, Policy: Policy{Key: k, Member: true, Respond: true, Report: true, Read: true}}
	}
	lookup := func(k Identity) (Peer, bool) { mu.RLock(); defer mu.RUnlock(); p, ok := peers[k]; return p, ok }
	at := func(i int, endpoint string) Peer {
		mu.Lock()
		defer mu.Unlock()
		k := Identity(ids[i].Public)
		p := peers[k]
		p.Endpoint = endpoint
		peers[k] = p
		return p
	}
	var tr [2]*Transport
	for i := range tr {
		n, err := NewTransport(ids[i], [32]byte{1}, lookup)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { n.Close() })
		if err = n.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		tr[i] = n
	}
	a, b = tr[0], tr[1]
	relay = newSlowRelay(t, b.Addr().String())
	toB = at(1, relay.front.LocalAddr().String())
	toA = at(0, a.Addr().String())
	return
}

// dialAfresh makes b dial a although it holds a session from a.
func dialAfresh(t *testing.T, ctx context.Context, b *Transport, toA Peer) {
	t.Helper()
	b.mu.Lock()
	if p := b.peerOf(toA.Key); p != nil {
		p.channel = nil
	}
	b.mu.Unlock()
	if _, err := b.Dial(ctx, toA); err != nil {
		t.Fatal(err)
	}
}

// A session that answers, slowly too, is kept; one that no longer answers is
// closed once the same peer connects again.
func TestOlderSessionThatDoesNotAnswerIsClosed(t *testing.T) {
	a, b, relay, toA, toB := relayedPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	old, err := a.Dial(ctx, toB)
	if err != nil {
		t.Fatal(err)
	}
	relay.delay.Store(int64(time.Second))
	if !old.answers(staleAnswerLimit) {
		t.Fatal("a slow session is taken as lost")
	}
	relay.delay.Store(0)
	relay.cut.Store(true)
	if old.answers(staleAnswerLimit) {
		t.Fatal("a cut session answers")
	}
	// The other side starts afresh: it holds no session to dial on.
	dialAfresh(t, ctx, b, toA)
	select {
	case <-old.conn.Context().Done():
	case <-time.After(3 * staleAnswerLimit):
		t.Fatal("the older session is still open")
	}
	now, err := a.Dial(ctx, toB)
	if err != nil || now == old || !now.live() {
		t.Fatal("the new session does not take over", err)
	}
}

// A session with every stream in use has none to be asked with: it is kept.
func TestOlderSessionWithEveryStreamInUseIsKept(t *testing.T) {
	a, b, _, toA, toB := relayedPair(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	old, err := a.Dial(ctx, toB)
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := old.conn.OpenStream(); err != nil {
			var full *quic.StreamLimitReachedError
			if !errors.As(err, &full) {
				t.Fatal(err)
			}
			break
		}
	}
	dialAfresh(t, ctx, b, toA)
	select {
	case <-old.conn.Context().Done():
		t.Fatal("a session with every stream in use is closed", context.Cause(old.conn.Context()))
	case <-time.After(2 * staleAnswerLimit):
	}
}
