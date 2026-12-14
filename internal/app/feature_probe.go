// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync/atomic"
	"time"
)

// featureProbe remembers the answer of a cluster feature check for a few
// seconds. The check reads the membership and every member's announced
// features (sorting and cloning them), so a per-query hot path asks it
// through the probe: it costs one atomic load per call and the real check at
// most once per ttl. A feature turns on when every node has it, which is
// slow, so a few seconds of delay changes nothing.
type featureProbe struct {
	at atomic.Int64 // unix nanoseconds of the last real check
	on atomic.Bool
}

func (p *featureProbe) get(now time.Time, ttl time.Duration, check func() bool) bool {
	at := p.at.Load()
	if at != 0 && now.UnixNano()-at < int64(ttl) {
		return p.on.Load()
	}
	on := check()
	p.on.Store(on)
	p.at.Store(now.UnixNano())
	return on
}
