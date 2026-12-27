// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/jay94ks/seafield/internal/logsub"
)

// All requests of an HTTP/2 client share one TCP connection. What the kernel
// has taken from the gateway goes out in that order, so a large answer that a
// slow client has yet to receive stands in front of every later one.

const (
	// clientUnsentBytes is how much a client connection keeps in the kernel
	// beyond what the network has taken. The rest stays in the HTTP/2 server,
	// which sends small answers between the parts of a large one.
	clientUnsentBytes = 128 << 10
	// clientRetransmitMS is the longest pause between two attempts to send lost
	// data again. The kernel doubles the pause up to two minutes otherwise, and
	// a client whose network is back waits it out.
	clientRetransmitMS = 2000
	// clientSilentMS is how long a client may acknowledge nothing before its
	// connection ends. Without it the kernel counts attempts, and with the
	// short pauses above it would give up after half a minute. It is what TCP
	// keepalive allows a connection with nothing to send.
	clientSilentMS = 150_000
)

var clientOptionsOnce sync.Once

// tuneClient sets the options of an accepted client connection. An option the
// kernel does not know is left out: the connection works without it.
func tuneClient(c net.Conn) {
	conn, ok := c.(*net.TCPConn)
	if !ok {
		return
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return
	}
	var unsent, silent, retransmit error
	if raw.Control(func(fd uintptr) {
		unsent = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_NOTSENT_LOWAT, clientUnsentBytes)
		if silent = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, clientSilentMS); silent != nil {
			retransmit = silent
			return
		}
		retransmit = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_RTO_MAX_MS, clientRetransmitMS)
	}) != nil {
		return
	}
	clientOptionsOnce.Do(func() {
		state := func(err error) string {
			if err != nil {
				return "not set (" + err.Error() + ")"
			}
			return "set"
		}
		logsub.Infof(logsub.Ingress, "ingress: client connections: unsent data limit %s, silence limit %s, retransmission pause limit %s", state(unsent), state(silent), state(retransmit))
	})
}

// clientGrace is the most a request may outlast its route's time limit because
// the client was slow to take the answer.
var clientGrace = time.Minute

// routeClock ends a request at its route's time limit. Time spent waiting for
// the client to take the answer does not count, up to clientGrace: the limit is
// for the backend, and a slow client must not lose an answer that was ready.
type routeClock struct {
	mu      sync.Mutex
	timer   *time.Timer
	cancel  context.CancelCauseFunc
	waited  time.Duration
	since   time.Time // when the write in progress began, zero without one
	granted time.Duration
	strict  bool
	done    bool
}

// newRouteClock starts the clock. It cancels with context.DeadlineExceeded.
func newRouteClock(d time.Duration, cancel context.CancelCauseFunc) *routeClock {
	c := &routeClock{cancel: cancel}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timer = time.AfterFunc(d, c.expire)
	return c
}

func (c *routeClock) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return
	}
	waited := c.waited
	if !c.since.IsZero() {
		waited += time.Since(c.since)
	}
	if more := min(waited, clientGrace) - c.granted; !c.strict && more > time.Millisecond {
		c.granted += more
		c.timer.Reset(more)
		return
	}
	c.done = true
	c.cancel(context.DeadlineExceeded)
}

// write brackets one write to the client.
func (c *routeClock) write(f func() (int, error)) (int, error) {
	if c == nil {
		return f()
	}
	c.mu.Lock()
	c.since = time.Now()
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.waited += time.Since(c.since)
		c.since = time.Time{}
		c.mu.Unlock()
	}()
	return f()
}

// hold makes the limit exact again, for a response that stays open.
func (c *routeClock) hold() {
	c.mu.Lock()
	c.strict = true
	c.mu.Unlock()
}

func (c *routeClock) stop() {
	c.mu.Lock()
	c.done = true
	c.timer.Stop()
	c.mu.Unlock()
}

// unblockWrites ends a write that is blocked on the client once ctx ends. The
// returned function must be called before the handler returns: the writer must
// not be touched after that. client is the connection to close instead, for a
// hijacked one.
func unblockWrites(ctx context.Context, w http.ResponseWriter, client net.Conn) func() {
	ran := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(ran)
		if client != nil {
			_ = client.Close()
		} else {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
		}
	})
	return func() {
		if !stop() {
			<-ran
		}
	}
}
