// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// ContainerChannel serializes bounded records on one authenticated original
// intent. Receive has one owner; Send may be shared by output/heartbeat.
type ContainerChannel struct {
	ctx            *sessionContext
	cancel         context.CancelFunc
	stop           func() bool
	stopped        chan struct{}
	conn           *sfcp.Session
	stream         sfcp.DuplexStream
	request        uint64
	intent         containerops.SessionIntent
	client         bool
	sendMu         sync.Mutex
	sent, received containerops.SessionFlow
	release        sync.Once
	receiveStopped atomic.Bool
	// renewal checks a client's renew record on a server channel and
	// returns the new session's expiry; nil refuses renew records.
	// passRenew hands checked renew records to the reader too (a relay
	// forwards them to the next server).
	renewal   func(raw []byte) (access.Session, error)
	passRenew bool
	renewed   atomic.Pointer[access.Session]
}

// Session is the latest session the client renewed this channel's login
// to, or original when it renewed none.
func (c *ContainerChannel) Session(original access.Session) access.Session {
	if s := c.renewed.Load(); s != nil {
		return *s
	}
	return original
}

func newContainerChannel(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, request uint64, intent containerops.SessionIntent, expires int64, client bool) (*ContainerChannel, error) {
	duplex, ok := stream.(sfcp.DuplexStream)
	if !ok || intent.Validate() != nil {
		return nil, sfcp.ErrAdmission
	}
	clock, cancel := withSessionDeadline(ctx, time.Unix(expires, 0))
	c := &ContainerChannel{ctx: clock, cancel: cancel, conn: conn, stream: duplex, request: request, intent: intent, client: client, stopped: make(chan struct{}), sent: containerops.SessionFlow{Intent: intent.Digest()}, received: containerops.SessionFlow{Intent: intent.Digest()}}
	if err := stream.SetDeadline(time.Time{}); err != nil {
		cancel()
		return nil, err
	}
	c.stop = context.AfterFunc(clock, func() { stream.CancelRead(1); stream.CancelWrite(1); close(c.stopped) })
	return c, nil
}

func (c *ContainerChannel) Context() context.Context { return c.ctx }
func (c *ContainerChannel) Receive() (containerops.SessionRecord, error) {
	var zero containerops.SessionRecord
	if c.receiveStopped.Load() {
		return zero, context.Canceled
	}
	if err := c.ctx.Err(); err != nil {
		return zero, err
	}
	if err := c.stream.SetReadDeadline(time.Now().Add(60 * time.Second)); err != nil {
		return zero, err
	}
	if c.receiveStopped.Load() {
		_ = c.stream.SetReadDeadline(time.Now())
	}
	r, err := sfcp.ReadSessionRecord(c.stream, c.request, c.intent.Digest())
	if err != nil {
		return zero, err
	}
	if err = c.conn.Admit(sfcp.Frame{Purpose: sfcp.ContainerSession, Kind: 5}, sfcp.ContainerSession, false); err != nil {
		return zero, err
	}
	next, err := c.received.Accept(c.intent.Spec, c.intent.Target, r, !c.client)
	if err != nil {
		return zero, err
	}
	c.received = next
	if r.Kind == "renew" && !c.client {
		if c.renewal == nil {
			return zero, sfcp.ErrAdmission
		}
		session, err := c.renewal(r.Data)
		if err != nil || !c.ctx.Extend(time.Unix(session.ExpiresAt, 0)) {
			return zero, sfcp.ErrAdmission
		}
		c.renewed.Store(&session)
		if !c.passRenew {
			return c.Receive()
		}
	}
	return r, nil
}

// Renew sends session, the renewed login of this channel's session, so the
// server keeps the stream open until the new session's expiry (0.1.0
// baseline: every server takes it).
func (c *ContainerChannel) Renew(session access.Session) error {
	raw, err := json.Marshal(session)
	if err != nil {
		return err
	}
	return c.Send(containerops.SessionRecord{Kind: "renew", Data: raw})
}
func (c *ContainerChannel) Send(r containerops.SessionRecord) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if err := c.ctx.Err(); err != nil {
		return err
	}
	r.Schema, r.Sequence = 1, c.sent.Sequence+1
	next, err := c.sent.Accept(c.intent.Spec, c.intent.Target, r, c.client)
	if err != nil {
		return err
	}
	if err = c.stream.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		c.cancel()
		return err
	}
	if err = sfcp.WriteSessionRecord(c.stream, c.request, c.intent.Digest(), r); err != nil {
		// A partial frame cannot be followed by a fresh frame/sequence on
		// the same byte stream. Close this I/O lifetime; status uses its
		// separate original-ID request and never retries this send.
		c.cancel()
		return err
	}
	c.sent = next
	if r.Kind == "renew" {
		// The server ends the stream if it refuses the renewal; this
		// side's own deadline follows the session it sent.
		var session access.Session
		if json.Unmarshal(r.Data, &session) == nil {
			c.ctx.Extend(time.Unix(session.ExpiresAt, 0))
		}
	}
	return nil
}

// StopReceive interrupts only the reader so its goroutine can be joined after
// process output ends. The server may still send its final receipt/end record.
func (c *ContainerChannel) StopReceive() {
	c.receiveStopped.Store(true)
	_ = c.stream.SetReadDeadline(time.Now())
}

// releaseContext leaves normal EOF/connection ownership to the transport.
func (c *ContainerChannel) releaseContext() {
	c.release.Do(func() {
		if !c.stop() {
			<-c.stopped
		}
		c.cancel()
	})
}
func (c *ContainerChannel) Close() error {
	c.releaseContext()
	c.stream.CancelRead(0)
	c.stream.CancelWrite(0)
	return nil
}
