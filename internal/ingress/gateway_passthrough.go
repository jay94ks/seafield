// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"errors"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/l4"
	"github.com/jay94ks/seafield/internal/logsub"
)

// TLS passthrough at the gateway (ingress-l4.md): on a port where the tree
// has a passthrough seat, the gateway reads each connection's ClientHello
// before it reaches the HTTP server. A server name that matches a seat placed
// here is handed to the L4 engine, which relays the bytes to a backend of the
// seat's slot without terminating TLS. Every other connection (no server
// name, another host, not TLS) is replayed byte for byte to the HTTP server,
// so the host's other ports and every terminated host are unaffected.

// maxPeekingConnections bounds the connections waiting for their ClientHello
// on one gateway; each holds a goroutine and at most one TLS record.
const maxPeekingConnections = 512

// peekCounter counts the connections being read.
type peekCounter struct{ n atomic.Int32 }

func (c *peekCounter) tryAdd(limit int32) bool {
	if c.n.Add(1) > limit {
		c.n.Add(-1)
		return false
	}
	return true
}
func (c *peekCounter) done() { c.n.Add(-1) }

// readsServerNames is whether connections on this gateway's port are read
// for their server name: a TLS gateway whose port the tree's passthrough
// seats use.
func (g *sharedGateway) readsServerNames() bool {
	if !g.definition.TLS {
		return false
	}
	rt := g.manager.tree.Load()
	return rt != nil && rt.passPorts[g.gatewayPort()]
}

// notePassthrough logs why a connection on the passthrough port was closed,
// once per change of reason (never a line per connection).
func (g *sharedGateway) notePassthrough(why string) {
	logsub.Changed(logsub.Ingress, "passthrough/"+strconv.Itoa(int(g.gatewayPort())), "ingress gateway %s: %s", g.definition.Address, why)
}

// route reads c's ClientHello and sends c to the passthrough seat its server
// name matches, or on to the HTTP server.
func (g *sharedGateway) route(c *gatewayConn) {
	name, replay, err := l4.PeekServerName(c.Conn, l4.MaxClientHello, l4.DefaultHelloTimeout)
	g.peeking.done()
	c.Conn = replay
	switch {
	case err == nil:
	case errors.Is(err, l4.ErrNotTLS):
		// Plain bytes: the HTTP server answers them as it always did.
		g.toHTTP(c)
		return
	case errors.Is(err, l4.ErrHelloTooLarge):
		g.notePassthrough("a ClientHello over the limit: closed")
		c.Close()
		return
	default:
		g.notePassthrough("a client did not send its ClientHello in time: closed")
		c.Close()
		return
	}
	rt := g.manager.tree.Load()
	h, ok := host(name)
	if rt == nil || !ok || name == "" {
		g.toHTTP(c)
		return
	}
	m := rt.view.Match(h, g.gatewayPort(), "/")
	seat, pass := rt.view.Passthrough(m)
	if !pass {
		g.toHTTP(c)
		return
	}
	// A passed-through host is never terminated here: a connection that this
	// node does not serve for it ends, with one reason for the port.
	if !g.placed(rt, m) {
		g.notePassthrough("a passthrough host is not placed on this gateway: closed")
		c.Close()
		return
	}
	if !g.manager.handoffL4(seat, c) {
		g.notePassthrough("a passthrough seat is not served here (switched off or not synced yet): closed")
	}
	c.Close()
}

// toHTTP gives c to the HTTP server's second listener; a server that does not
// take it in a second ends it.
func (g *sharedGateway) toHTTP(c *gatewayConn) {
	g.mu.RLock()
	fallback := g.fallback
	g.mu.RUnlock()
	if fallback == nil || !fallback.put(c) {
		c.Close()
	}
}

// fallbackListener is the HTTP server's listener of connections the gateway
// already read.
type fallbackListener struct {
	addr net.Addr
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newFallbackListener(addr net.Addr) *fallbackListener {
	return &fallbackListener{addr: addr, ch: make(chan net.Conn, 64), done: make(chan struct{})}
}

func (f *fallbackListener) put(c net.Conn) bool {
	select {
	case <-f.done:
		return false
	default:
	}
	t := time.NewTimer(time.Second)
	defer t.Stop()
	select {
	case f.ch <- c:
		select {
		case <-f.done:
			// Closed while it was being put: nobody will accept it.
			f.drain()
		default:
		}
		return true
	case <-f.done:
	case <-t.C:
	}
	return false
}

func (f *fallbackListener) Accept() (net.Conn, error) {
	select {
	case c := <-f.ch:
		return c, nil
	case <-f.done:
		return nil, net.ErrClosed
	}
}

func (f *fallbackListener) Close() error {
	f.once.Do(func() {
		close(f.done)
		f.drain()
	})
	return nil
}

func (f *fallbackListener) drain() {
	for {
		select {
		case c := <-f.ch:
			_ = c.Close()
		default:
			return
		}
	}
}

func (f *fallbackListener) Addr() net.Addr { return f.addr }
