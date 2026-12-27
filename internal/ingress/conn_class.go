// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"net"
	"net/http/httptrace"
	"sync"
)

// classedConn is a backend connection that is carried differently while its
// response stays open (a granted connection between nodes).
type classedConn interface {
	SetRealtime()
	SetOrdinary()
}

// connClass follows the backend connection of one request.
type connClass struct {
	mu   sync.Mutex
	conn classedConn
}

// trace watches which connection the request gets. A reused one is ordinary
// again until this request's response shows what it is.
func (c *connClass) trace(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		conn := classedOf(info.Conn)
		if conn != nil && info.Reused {
			conn.SetOrdinary()
		}
		c.mu.Lock()
		c.conn = conn
		c.mu.Unlock()
	}})
}

func (c *connClass) realtime() {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		conn.SetRealtime()
	}
}

// classedOf looks through wrappers such as TLS.
func classedOf(conn net.Conn) classedConn {
	for conn != nil {
		if c, ok := conn.(classedConn); ok {
			return c
		}
		wrapper, ok := conn.(interface{ NetConn() net.Conn })
		if !ok {
			return nil
		}
		conn = wrapper.NetConn()
	}
	return nil
}
