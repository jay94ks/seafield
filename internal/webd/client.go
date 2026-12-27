// SPDX-License-Identifier: Apache-2.0

package webd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

// Keep asks sfcd at socket to hold, again and again, until ctx ends. It logs
// one line when the asking stops working and one when it works again, and
// waits retry between failed asks.
func Keep(ctx context.Context, socket, version string, retry time.Duration, logf func(string, ...any)) {
	var seq uint64
	failing := false
	for ctx.Err() == nil {
		next, err := ask(ctx, socket, Request{Version: Version, Op: OpHold, After: seq, SFWD: version})
		if err == nil {
			if failing {
				failing = false
				logf("sfcd answers the web daemon's ask again")
			}
			seq = next
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if !failing {
			failing = true
			logf("asking sfcd to hold failed: %v; trying again every %s", err, retry)
		}
		select {
		case <-ctx.Done():
		case <-time.After(retry):
		}
	}
}

// exchange sends one request on its own connection and reads the answer.
func exchange(ctx context.Context, socket string, rq Request) (Response, error) {
	var r Response
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return r, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetDeadline(time.Now().Add(MaxWait + 15*time.Second))
	if err := json.NewEncoder(c).Encode(rq); err != nil {
		return r, err
	}
	if err := json.NewDecoder(c).Decode(&r); err != nil {
		return r, err
	}
	if r.Error != "" {
		return r, remoteError(r.Error)
	}
	return r, nil
}

// remoteError is a refusal sfcd answered.
type remoteError string

func (e remoteError) Error() string { return string(e) }

// unknownOp: sfcd knows no writer ask.
func unknownOp(err error) bool {
	var e remoteError
	return errors.As(err, &e) && string(e) == fmt.Sprintf("operation %q is not known", OpWriter)
}

func askWriter(ctx context.Context, socket string, rq Request) (WriterAnswer, error) {
	r, err := exchange(ctx, socket, rq)
	if err != nil {
		return WriterAnswer{}, err
	}
	if r.Writer == nil {
		return WriterAnswer{}, errors.New("sfcd answered no writer")
	}
	return *r.Writer, nil
}

func ask(ctx context.Context, socket string, rq Request) (uint64, error) {
	r, err := exchange(ctx, socket, rq)
	if err != nil {
		return 0, err
	}
	if r.Hold == nil {
		return 0, errors.New("sfcd answered no hold")
	}
	return r.Hold.Seq, nil
}
