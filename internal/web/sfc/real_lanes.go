// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

// The reads of one login run on up to readLanes sfcd connections, so a
// screen that needs many calls does not send them one at a time. Lane 0 is
// the login's own connection; every other exchange (login tickets are bound
// to their connection, writes keep their order) stays on it. The session is
// bound to the session key, not to a connection, so it works on all of
// them.
const readLanes = 4

// extraReads bounds the reads running outside the logins' own connections,
// over all logins: sfcd answers at most 16 user requests at once, for the
// web, the CLI and relaying nodes together.
const extraReads = 8

// CodeReadWait: a read found no free sfcd connection in time.
const CodeReadWait Code = "read-wait"

type lanes struct {
	own   chan struct{} // held by the read on lane 0
	extra chan struct{} // held by the reads on the other lanes
	// guarded by realConn.mu
	busy    [readLanes - 1]bool
	clients [readLanes - 1]*userauth.Client // made on first use
}

func newLanes() lanes {
	return lanes{own: make(chan struct{}, 1), extra: make(chan struct{}, readLanes-1)}
}

// lane gives the client for one exchange of ctx. A read request's exchange
// waits for a free read connection; done gives it back.
func (c *realConn) lane(ctx context.Context, m string) (userauth.Client, func(), error) {
	r := readingOf(ctx)
	if r == nil {
		return c.c, func() {}, nil
	}
	borrowed, err := c.takeLane(ctx, r, m)
	if err != nil {
		return userauth.Client{}, nil, err
	}
	freeOwn := func() { <-c.lanes.own }
	freeExtra := func() { <-c.extraReads; <-c.lanes.extra }
	// Asked after the wait: the browser may have left meanwhile.
	if !r.start() {
		if borrowed {
			freeExtra()
		} else {
			freeOwn()
		}
		return userauth.Client{}, nil, fail(m, CodeTransport, unwanted)
	}
	if !borrowed {
		return c.c, freeOwn, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		freeExtra()
		return userauth.Client{}, nil, fail(m, CodeClosed, "connection closed")
	}
	// A slot is held, so one of the extra lanes is free.
	i := 0
	for c.lanes.busy[i] {
		i++
	}
	x, err := c.extraClient(i)
	if err != nil {
		freeExtra()
		return userauth.Client{}, nil, fail(m, CodeTransport, err.Error())
	}
	c.lanes.busy[i] = true
	return *x, func() {
		c.mu.Lock()
		c.lanes.busy[i] = false
		c.mu.Unlock()
		freeExtra()
	}, nil
}

// takeLane takes lane 0 (false) or an extra lane (true): an extra one needs
// one of the login's slots and one of those all logins share. The wait ends
// when the read is no longer wanted or has waited too long.
func (c *realConn) takeLane(ctx context.Context, r *Reading, m string) (bool, error) {
	select {
	case c.lanes.own <- struct{}{}:
		return false, nil
	default:
	}
	late := time.NewTimer(time.Until(r.waitUntil))
	defer late.Stop()
	// slot is nil once this read holds one of the login's extra slots;
	// shared is nil until then.
	slot, shared := c.lanes.extra, chan struct{}(nil)
	giveBack := func() {
		if slot == nil {
			<-c.lanes.extra
		}
	}
	for {
		select {
		case c.lanes.own <- struct{}{}:
			giveBack()
			return false, nil
		case slot <- struct{}{}:
			slot, shared = nil, c.extraReads
		case shared <- struct{}{}:
			return true, nil
		case <-r.gone:
			giveBack()
			return false, fail(m, CodeTransport, unwanted)
		case <-late.C:
		case <-ctx.Done():
		}
		if ctx.Err() != nil || !time.Now().Before(r.waitUntil) {
			giveBack()
			r.waitedOut.Store(true)
			return false, fail(m, CodeReadWait, "every sfcd connection for reads stayed busy; read again")
		}
	}
}

// extraClient is the login's client on extra connection i. c.mu is held.
func (c *realConn) extraClient(i int) (*userauth.Client, error) {
	if x := c.lanes.clients[i]; x != nil {
		return x, nil
	}
	peer := c.peer
	mesh, err := sfcp.NewTransport(c.c.Self, c.c.Cluster, func(key sfcp.Identity) (sfcp.Peer, bool) { return peer, key == peer.Key })
	if err != nil {
		return nil, err
	}
	x := c.c
	x.Mesh = mesh
	c.lanes.clients[i] = &x
	return &x, nil
}
