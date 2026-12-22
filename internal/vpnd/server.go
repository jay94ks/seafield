// SPDX-License-Identifier: Apache-2.0

package vpnd

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"
)

// Service is what sfcd answers. Seats and Keys wait until their version is
// after `after` or ctx ends, and then answer with what they have.
type Service interface {
	Seats(ctx context.Context, after uint64) (SeatsAnswer, error)
	Allowed(ctx context.Context, tenant, app, key, source string) (AllowedAnswer, error)
	Keys(ctx context.Context, tenant, app string, after uint64) (KeysAnswer, error)
	Occupy(ctx context.Context, tenant, app, key, address string, up bool) error
}

// MaxWait bounds one long wait on the sfcd side. The answer after it is the
// current state with the unchanged version, and sfvd asks again.
const MaxWait = 30 * time.Second

// Serve answers the requests of l until ctx ends. Each connection carries one
// request; a slow or silent peer holds only its own connection.
func Serve(ctx context.Context, l net.Listener, s Service) error {
	go func() { <-ctx.Done(); l.Close() }()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go serveOne(ctx, c, s)
	}
}

func serveOne(ctx context.Context, c net.Conn, s Service) {
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var rq Request
	if err := json.NewDecoder(c).Decode(&rq); err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
	c.SetWriteDeadline(time.Now().Add(MaxWait + 10*time.Second))
	json.NewEncoder(c).Encode(answer(ctx, s, rq))
}

func answer(ctx context.Context, s Service, rq Request) (r Response) {
	if rq.Version != Version {
		return Response{Error: fmt.Sprintf("contract version %d is not supported (this side speaks %d)", rq.Version, Version)}
	}
	var err error
	switch rq.Op {
	case OpSeats:
		wctx, cancel := context.WithTimeout(ctx, MaxWait)
		defer cancel()
		var a SeatsAnswer
		if a, err = s.Seats(wctx, rq.After); err == nil || wctx.Err() != nil {
			return Response{Seats: &a}
		}
	case OpKeys:
		wctx, cancel := context.WithTimeout(ctx, MaxWait)
		defer cancel()
		var a KeysAnswer
		if a, err = s.Keys(wctx, rq.Tenant, rq.App, rq.After); err == nil || wctx.Err() != nil {
			return Response{Keys: &a}
		}
	case OpAllow:
		var a AllowedAnswer
		if a, err = s.Allowed(ctx, rq.Tenant, rq.App, rq.Key, rq.Source); err == nil {
			return Response{Allowed: &a}
		}
	case OpOccupy:
		if err = s.Occupy(ctx, rq.Tenant, rq.App, rq.Key, rq.Address, rq.Up); err == nil {
			return Response{}
		}
	default:
		return Response{Error: fmt.Sprintf("operation %q is not known", rq.Op)}
	}
	return Response{Error: err.Error()}
}
