// SPDX-License-Identifier: Apache-2.0

package app

import (
	"io"
	"sync"
	"time"
)

// forwardDrainLimit is how long a stopping sfcd lets the forwarded requests in
// progress finish. A gateway holds new requests for longer than a restart.
const forwardDrainLimit = 2 * time.Second

// forwardQuiet is how long a connection with no byte to the gateway, after one
// was sent, is still taken to be in the middle of an answer. A connection
// just opened is given the same time to carry its request.
const forwardQuiet = 200 * time.Millisecond

// Every forwarded connection is drained alike: the node does not see whether
// the gateway serves a request or a long-lived stream on it.

// forwardSet holds the backend connections this node forwards for gateways.
type forwardSet struct {
	mu       sync.Mutex
	stopping bool
	open     map[*forwardConn]struct{}
}

// forwardConn is one forwarded backend connection. A gateway writes a request
// to it and reads the answer.
type forwardConn struct {
	io.ReadWriteCloser
	set *forwardSet
	// asked is set from a byte of a request until a byte of the answer; last
	// is when the connection was opened or last answered. Both are under
	// set.mu.
	asked bool
	last  time.Time
}

// add takes c into the set, or reports that this node takes no more.
func (s *forwardSet) add(c io.ReadWriteCloser) (io.ReadWriteCloser, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return nil, false
	}
	f := &forwardConn{ReadWriteCloser: c, set: s, last: time.Now()}
	if s.open == nil {
		s.open = map[*forwardConn]struct{}{}
	}
	s.open[f] = struct{}{}
	return f, true
}

func (c *forwardConn) Write(p []byte) (int, error) {
	c.set.mu.Lock()
	c.asked = true
	c.set.mu.Unlock()
	return c.ReadWriteCloser.Write(p)
}

func (c *forwardConn) Read(p []byte) (int, error) {
	n, err := c.ReadWriteCloser.Read(p)
	if n > 0 {
		c.set.mu.Lock()
		c.asked, c.last = false, time.Now()
		c.set.mu.Unlock()
	}
	return n, err
}

// CloseWrite ends the request's half of the connection.
func (c *forwardConn) CloseWrite() error {
	if h, ok := c.ReadWriteCloser.(interface{ CloseWrite() error }); ok {
		return h.CloseWrite()
	}
	return c.ReadWriteCloser.Close()
}

func (c *forwardConn) Close() error {
	c.set.mu.Lock()
	delete(c.set.open, c)
	c.set.mu.Unlock()
	return c.ReadWriteCloser.Close()
}

// drain takes no new connection, closes each one as soon as no request is in
// progress on it, and returns when none is left or after limit. It reports how
// many it waited for and how many were still busy at the end.
func (s *forwardSet) drain(limit time.Duration) (waited, cut int) {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	end := time.Now().Add(limit)
	for first := true; ; first = false {
		var idle []*forwardConn
		s.mu.Lock()
		now := time.Now()
		for c := range s.open {
			if !c.asked && now.Sub(c.last) >= forwardQuiet {
				idle = append(idle, c)
			}
		}
		busy := len(s.open) - len(idle)
		s.mu.Unlock()
		for _, c := range idle {
			_ = c.Close()
		}
		if first {
			waited = busy
		}
		if busy == 0 || !now.Before(end) {
			return waited, busy
		}
		time.Sleep(20 * time.Millisecond)
	}
}
