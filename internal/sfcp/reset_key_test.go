// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/identity"
	quic "github.com/quic-go/quic-go"
)

// Only one side holds the session: the other node is killed and starts again on
// its port without connecting back. A process that does not have the node's
// identity, which covers one that cannot compute the token, ends nothing.
func TestRestartedNodeResetsItsEarlierConnections(t *testing.T) {
	for _, same := range []bool{true, false} {
		var ids [3]*identity.Identity
		for i := range ids {
			id, err := identity.Create(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ids[i] = id
		}
		var mu sync.RWMutex
		peers := map[Identity]Peer{}
		for i, name := range []string{"node-a", "node-b", "node-c"} {
			k := Identity(ids[i].Public)
			peers[k] = Peer{ID: name, Policy: Policy{Key: k, Member: true, Respond: true, Report: true, Read: true}}
		}
		lookup := func(k Identity) (Peer, bool) { mu.RLock(); defer mu.RUnlock(); p, ok := peers[k]; return p, ok }
		start := func(i int, addr string) *Transport {
			n, err := NewTransport(ids[i], [32]byte{1}, lookup)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { n.Close() })
			if err = n.Listen(addr); err != nil {
				t.Fatal(err)
			}
			return n
		}
		a, b := start(0, "127.0.0.1:0"), start(1, "127.0.0.1:0")
		addr := b.Addr().String()
		mu.Lock()
		target := peers[Identity(ids[1].Public)]
		target.Endpoint = addr
		peers[target.Key] = target
		mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		old, err := a.Dial(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		// The socket goes first, so nothing tells the other side.
		_ = b.socket.Close()
		_ = b.Close()
		next := 1
		if !same {
			next = 2
		}
		start(next, addr)
		stream, err := old.conn.OpenStreamSync(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = stream.Write(make([]byte, 200))
		if !same {
			select {
			case <-old.conn.Context().Done():
				t.Fatal("another process ended the session", context.Cause(old.conn.Context()))
			case <-time.After(3 * time.Second):
			}
			continue
		}
		select {
		case <-old.conn.Context().Done():
		case <-time.After(5 * time.Second):
			t.Fatal("the earlier session is still open")
		}
		cause := context.Cause(old.conn.Context())
		var reset *quic.StatelessResetError
		if !errors.As(cause, &reset) || !peerWentAway(cause) || peerSaidShutdown(cause) {
			t.Fatal("ended as", cause)
		}
	}
}
