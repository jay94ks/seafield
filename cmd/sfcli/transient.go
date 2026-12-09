// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/userauth"
)

// transient reports a refusal that only means "ask again": no leader yet
// (election), the node is not ready, or a relayed reply was lost. Waiting
// paths retry it; authentication, permission and input refusals stay final.
func transient(err error) bool {
	var remote *userauth.Error
	if !errors.As(err, &remote) {
		return false
	}
	switch remote.Code {
	case "not-leader", "unavailable", "unknown":
		return true
	}
	return false
}

// refused reports a refusal the server sends before it submits anything
// (authentication, permission or input), so a submit refused this way was
// not applied.
func refused(err error) bool {
	var remote *userauth.Error
	if !errors.As(err, &remote) {
		return false
	}
	return remote.Code == "denied" || remote.Code == "invalid"
}

// transientPause is how long a waiting path rests after a transient refusal.
var transientPause = time.Second

// transientLimit bounds how long a waiting path keeps asking again while
// every answer is a transient refusal. An election or a lost reply clears
// within seconds; a book the server cannot read answers "unavailable" for
// ever, and sfcli then stops with that answer instead of waiting on it.
var transientLimit = 2 * time.Minute

// transientRun counts one unbroken run of transient refusals.
type transientRun struct{ since time.Time }

// again reports whether err is a transient refusal and the run it belongs
// to is still shorter than transientLimit. Any other answer, nil included,
// ends the run.
func (r *transientRun) again(err error) bool {
	if !transient(err) {
		r.since = time.Time{}
		return false
	}
	if r.since.IsZero() {
		r.since = time.Now()
	}
	return time.Since(r.since) < transientLimit
}

// pauseFor waits d, or reports false once ctx ends first.
func pauseFor(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// settleSend sends an operation with first and, while the answer is a
// transient refusal, asks again with again until ctx ends. again must only
// read the saved result or resend the same signed original, which the
// server deduplicates by its ID, so a retry never makes a second change.
func settleSend[R any](ctx context.Context, first, again func() (R, error)) (R, error) {
	reply, err := first()
	var run transientRun
	for run.again(err) && pauseFor(ctx, transientPause) {
		reply, err = again()
	}
	return reply, err
}
