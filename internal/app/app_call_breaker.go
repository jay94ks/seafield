// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/logsub"
)

// appBreakerCooloff is how long, after one appCall timed out against a
// leader, the others to that same leader and term fail at once. It bounds a
// pass at about one deadline instead of one per app; after it, the next call
// asks again.
const appBreakerCooloff = 20 * time.Second

// appBreakerKey names the leader a call went to: a new leader or a new term is
// a different key and starts with a closed breaker.
type appBreakerKey struct {
	leader string
	term   uint64
}

// appCallBreaker remembers the last leader and term whose appCall timed out.
type appCallBreaker struct {
	mu      sync.Mutex
	key     appBreakerKey
	at      time.Time
	tripped bool
}

// run makes one appCall. A remote call (to another node's leader) is refused at
// once while the breaker for its key is open, and a timeout opens it, logged
// once per trip. Other calls, and other outcomes, pass through unchanged.
func (b *appCallBreaker) run(ctx context.Context, key appBreakerKey, remote bool, deadline time.Duration, method string, call func(ctx context.Context, step func(stage, leader string)) (cluster.ManagementReply, error)) (cluster.ManagementReply, error) {
	if remote {
		b.mu.Lock()
		open := b.tripped && b.key == key && time.Since(b.at) < appBreakerCooloff
		since := time.Since(b.at)
		b.mu.Unlock()
		if open {
			return cluster.ManagementReply{}, fmt.Errorf("%w: %s refused at once, the call to leader %s (term %d) timed out %s ago", errAppCallTimeout, method, key.leader, key.term, since.Round(time.Millisecond))
		}
	}
	reply, err := boundedAppCall(ctx, deadline, method, call)
	if remote && isAppCallTimeout(err) {
		b.mu.Lock()
		first := !b.tripped || b.key != key || time.Since(b.at) >= appBreakerCooloff
		b.key, b.at, b.tripped = key, time.Now(), true
		b.mu.Unlock()
		if first {
			logsub.Warnf(logsub.Engine, "app calls to leader %s (term %d) are refused at once for %s: %s timed out after %s", key.leader, key.term, appBreakerCooloff, method, deadline)
		}
	}
	return reply, err
}
