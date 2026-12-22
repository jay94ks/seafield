// SPDX-License-Identifier: Apache-2.0

package vpnd

import (
	"context"
	"encoding/json"
	"errors"
	"net"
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
func (c Client) Occupy(ctx context.Context, tenant, app, key, address string, up bool) error {
	_, err := c.call(ctx, Request{Op: OpOccupy, Tenant: tenant, App: app, Key: key, Address: address, Up: up})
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
