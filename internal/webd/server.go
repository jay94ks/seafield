// SPDX-License-Identifier: Apache-2.0

package webd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"syscall"
	"time"
	"unicode"
)

// Presence is sfcd's live view of its server's sfwd. Nothing of it is stored.
type Presence struct {
	// Now defaults to time.Now.
	Now func() time.Time
	// Logf takes one line each time sfwd comes or goes.
	Logf func(string, ...any)
	// Wait bounds one ask (MaxWait) and Lease how long after the last one
	// sfwd still counts (Lease); tests shorten them.
	Wait, Lease time.Duration
	// Writer answers a writer ask; nil answers that there is no writer rule.
	Writer func(ctx context.Context, do string, term, seq uint64) WriterAnswer

	mu      sync.Mutex
	open    int
	last    time.Time // when the last ask ended
	version string
	up      bool // as last logged
}

// State is what sfcd knows of sfwd: whether it is there, its version, and
// when it is not, when it last was (zero: never since this sfcd started).
type State struct {
	Up      bool
	Version string
	Seen    time.Time
}

func (p *Presence) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Presence) times() (wait, lease time.Duration) {
	wait, lease = p.Wait, p.Lease
	if wait == 0 {
		wait = MaxWait
	}
	if lease == 0 {
		lease = Lease
	}
	return wait, lease
}

// State reads the presence; a lease that ran out is logged here.
func (p *Presence) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, lease := p.times()
	s := State{Version: p.version, Up: p.open > 0 || !p.last.IsZero() && p.now().Sub(p.last) < lease}
	if !s.Up {
		s.Seen = p.last
		if p.up {
			p.up = false
			p.logf("web daemon: absent: no ask since %s", p.last.Format(time.RFC3339))
		}
	}
	return s
}

func (p *Presence) logf(format string, a ...any) {
	if p.Logf != nil {
		p.Logf(format, a...)
	}
}

func (p *Presence) asked(version string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.open++
	p.version = version
	if !p.up {
		p.up = true
		p.logf("web daemon: up (sfwd %s)", version)
	}
}

func (p *Presence) answered() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.open--
	p.last = p.now()
}

// maxConns bounds the connections served at once; a sfwd holds one.
const maxConns = 8

// acceptRetry is the pause after an accept that failed.
const acceptRetry = time.Second

// Listener is the part of *net.UnixListener that Serve uses.
type Listener interface {
	AcceptUnix() (*net.UnixConn, error)
	Close() error
}

// Serve answers l's asks until ctx ends or l is closed; an accept that fails
// otherwise is tried again. A connection of any user but uid or root is closed
// without an answer, and so is one past maxConns.
func Serve(ctx context.Context, l Listener, uid uint32, p *Presence) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	open := make(chan struct{}, maxConns)
	failing := false
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			if !failing {
				failing = true
				p.logf("web daemon: accept failed, trying again: %v", err)
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(acceptRetry):
			}
			continue
		}
		failing = false
		if got, err := peerUID(c); err != nil || got != uid && got != 0 {
			p.logf("web daemon: refused a connection of user %d: only %d is admitted (%v)", got, uid, err)
			c.Close()
			continue
		}
		select {
		case open <- struct{}{}:
		default:
			c.Close()
			continue
		}
		go func() {
			defer func() { <-open }()
			p.serveOne(ctx, c)
		}()
	}
}

func peerUID(c *net.UnixConn) (uint32, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var optErr error
	if err := raw.Control(func(fd uintptr) {
		cred, optErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if optErr != nil {
		return 0, optErr
	}
	return cred.Uid, nil
}

func (p *Presence) serveOne(ctx context.Context, c net.Conn) {
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var rq Request
	if err := json.NewDecoder(&limited{c: c, left: 4096}).Decode(&rq); err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
	reply := func(r Response) {
		c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		json.NewEncoder(c).Encode(r)
	}
	switch {
	case rq.Version != Version:
		reply(Response{Error: fmt.Sprintf("contract version %d is not supported (this side speaks %d)", rq.Version, Version)})
		return
	case rq.Op == OpWriter:
		a := WriterAnswer{Off: true}
		if p.Writer != nil {
			a = p.Writer(ctx, rq.Do, rq.Term, rq.Seq)
		}
		reply(Response{Writer: &a})
		return
	case rq.Op != OpHold:
		reply(Response{Error: fmt.Sprintf("operation %q is not known", rq.Op)})
		return
	}
	wait, lease := p.times()
	p.asked(cleanVersion(rq.SFWD))
	defer p.answered()
	// A sfwd that goes away ends its ask at once.
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		c.Read(make([]byte, 1))
	}()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-gone:
		return
	case <-t.C:
	}
	reply(Response{Hold: &HoldAnswer{Seq: rq.After, LeaseSeconds: int(lease / time.Second)}})
}

// cleanVersion keeps what a report may carry of a version.
func cleanVersion(v string) string {
	if len(v) > 64 {
		return ""
	}
	for _, r := range v {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return ""
		}
	}
	return v
}

// limited reads at most left bytes of c.
type limited struct {
	c    net.Conn
	left int
}

func (l *limited) Read(b []byte) (int, error) {
	if l.left <= 0 {
		return 0, fmt.Errorf("request too large")
	}
	n, err := l.c.Read(b[:min(len(b), l.left)])
	l.left -= n
	return n, err
}
