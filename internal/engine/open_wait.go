// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"errors"
	"io"
	"syscall"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/moby/moby/client"
)

// openRetry is how often OpenWait asks an engine that is not up yet.
const openRetry = 200 * time.Millisecond

// OpenWait is Open for sfcd's own start. A package upgrade restarts sfed and
// sfcd at the same time, so the engine's socket can be missing for a moment.
// It asks again until the engine answers or ctx ends. Only an engine that is
// not up is waited for: any other refusal, such as an unsupported API version,
// is returned at once.
func OpenWait(ctx context.Context, endpoint, owner string) (*Client, error) {
	started := time.Now()
	for waited := false; ; waited = true {
		c, err := Open(ctx, endpoint, owner)
		if err == nil {
			if waited {
				logsub.For(logsub.Engine).Info("engine is up", "endpoint", endpoint, "waited", time.Since(started).Round(time.Millisecond))
			}
			return c, nil
		}
		if !notUp(err) || ctx.Err() != nil {
			return nil, err
		}
		if !waited {
			logsub.For(logsub.Engine).Info("engine is not up yet; waiting for it", "endpoint", endpoint, "err", err)
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(openRetry):
		}
	}
}

// notUp reports whether err says that no engine is serving the socket: it is
// missing, nobody listens on it, or its engine went away during the call.
func notUp(err error) bool {
	return client.IsErrConnectionFailed(err) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}
