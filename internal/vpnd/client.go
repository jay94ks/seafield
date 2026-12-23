// SPDX-License-Identifier: Apache-2.0

package vpnd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
)

// Client is sfvd's side: each call dials, sends one request and reads one
// answer. Dial opens the connection (a unix socket in production, a pipe in
// tests).
type Client struct {
	Dial func(ctx context.Context) (net.Conn, error)
}

func (c Client) call(ctx context.Context, rq Request) (Response, error) {
	rq.Version = Version
	conn, err := c.Dial(ctx)
	if err != nil {
		return Response{}, err
	}
	defer conn.Close()
	// A cancelled wait closes the connection, which ends the read below.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err = json.NewEncoder(conn).Encode(rq); err != nil {
		return Response{}, err
	}
	var rs Response
	if err = json.NewDecoder(conn).Decode(&rs); err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, err
	}
	if rs.Error != "" {
		return Response{}, errors.New(rs.Error)
	}
	return rs, nil
}

var errShape = errors.New("vpnd: the answer lacks its body")

// Seats asks for the seats of this node, waiting while the version is after.
func (c Client) Seats(ctx context.Context, after uint64) (SeatsAnswer, error) {
	rs, err := c.call(ctx, Request{Op: OpSeats, After: after})
	if err == nil && rs.Seats == nil {
		err = errShape
	}
	if err != nil {
		return SeatsAnswer{}, err
	}
	return *rs.Seats, nil
}

// Allowed asks whether a client key may enter an app.
func (c Client) Allowed(ctx context.Context, tenant, app, key, source string) (AllowedAnswer, error) {
	rs, err := c.call(ctx, Request{Op: OpAllow, Tenant: tenant, App: app, Key: key, Source: source})
	if err == nil && rs.Allowed == nil {
		err = errShape
	}
	if err != nil {
		return AllowedAnswer{}, err
	}
	return *rs.Allowed, nil
}

// Keys waits for the key set of an app to move past a version.
func (c Client) Keys(ctx context.Context, tenant, app string, after uint64) (KeysAnswer, error) {
	rs, err := c.call(ctx, Request{Op: OpKeys, Tenant: tenant, App: app, After: after})
	if err == nil && rs.Keys == nil {
		err = errShape
	}
	if err != nil {
		return KeysAnswer{}, err
	}
	return *rs.Keys, nil
}

// Occupy reports that a client key took or released its address.
func (c Client) Occupy(ctx context.Context, tenant, app, key, address string, up bool, at time.Time) error {
	rq := Request{Op: OpOccupy, Tenant: tenant, App: app, Key: key, Address: address, Up: up}
	if !at.IsZero() {
		rq.At = at.UnixNano()
	}
	_, err := c.call(ctx, rq)
	return err
}

// Command waits for a command of this node (or its end).
func (c Client) Command(ctx context.Context, after uint64) (CommandAnswer, error) {
	rs, err := c.call(ctx, Request{Op: OpCommand, After: after})
	if err == nil && rs.Command == nil {
		err = errors.New("sfcd answered without a command")
	}
	if err != nil {
		return CommandAnswer{}, err
	}
	return *rs.Command, nil
}

// Report tells sfcd what sfvd holds. r.Op and r.Version are set here.
func (c Client) Report(ctx context.Context, r Request) error {
	r.Op = OpReport
	_, err := c.call(ctx, r)
	return err
}

// Packets opens the packet stream of the udp seat on port. The returned
// connection carries frames (internal/vpnd/packets) in both directions; the
// caller closes it. An error is sfcd's refusal or a failed connection.
func (c Client) Packets(ctx context.Context, port uint16) (net.Conn, error) {
	conn, err := c.Dial(ctx)
	if err != nil {
		return nil, err
	}
	// Only the answer is bounded by ctx; the stream outlives it.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	fail := func(err error) (net.Conn, error) {
		stop()
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if err = json.NewEncoder(conn).Encode(Request{Version: Version, Op: OpPackets, Port: port}); err != nil {
		return fail(err)
	}
	dec := json.NewDecoder(conn)
	var rs Response
	if err = dec.Decode(&rs); err != nil {
		return fail(err)
	}
	if rs.Error != "" {
		return fail(errors.New(rs.Error))
	}
	if !stop() {
		conn.Close()
		return nil, ctx.Err()
	}
	// The decoder may have read frame bytes ahead of the answer.
	r := io.MultiReader(dec.Buffered(), conn)
	var nl [1]byte // the answer's own line end is not a frame byte
	if _, err := io.ReadFull(r, nl[:]); err != nil || nl[0] != '\n' {
		conn.Close()
		return nil, errors.New("vpnd: the packets answer is not one line")
	}
	return &readAhead{Conn: conn, r: r}, nil
}

type readAhead struct {
	net.Conn
	r io.Reader
}

func (r *readAhead) Read(b []byte) (int, error) { return r.r.Read(b) }
