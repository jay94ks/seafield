// SPDX-License-Identifier: Apache-2.0

package vpnd

import (
	"slices"
	"sync"
	"time"
)

// Guard is the lease of sfvd: it stays open only while a Keys wait completes
// within Lease. When the waits stop completing (sfcd is gone, silent or cut
// off) it closes, and sfvd then refuses new peers and drops the current ones,
// because it can no longer learn of a revoked key. One reason is logged on
// entering the closed state and one on leaving it.
type Guard struct {
	Lease time.Duration
	Now   func() time.Time
	Logf  func(format string, args ...any)

	mu     sync.Mutex
	last   time.Time
	closed bool
}

// NewGuard starts a guard that counts its start as a completed wait.
func NewGuard(lease time.Duration, now func() time.Time, logf func(string, ...any)) *Guard {
	return &Guard{Lease: lease, Now: now, Logf: logf, last: now()}
}

// Beat records that a Keys wait completed (an answer came back).
func (g *Guard) Beat() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.last = g.Now()
	if g.closed {
		g.closed = false
		g.Logf("vpn lease restored: a Keys answer arrived again, peers are admitted")
	}
}

// Open reports whether new and current peers may stay.
func (g *Guard) Open() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.Now().Sub(g.last) <= g.Lease {
		return true
	}
	if !g.closed {
		g.closed = true
		g.Logf("vpn lease expired: no Keys answer within %s, refusing new peers and dropping current ones", g.Lease)
	}
	return false
}

// AllowCache keeps Allowed answers on the sfvd side. The Keys version is the
// version of one app's key set, so a cache serves one app (sfvd keeps one per
// seat); sharing one between apps would drop answers on another app's version. An answer is bound to
// the Keys version it was computed under: when the version moves, every
// kept answer is dropped, and an answer of an older version is not kept.
type AllowCache struct {
	Now      func() time.Time
	AllowTTL time.Duration // default 30s
	DenyTTL  time.Duration // default 5s
	Max      int           // default 4096

	mu      sync.Mutex
	version uint64
	m       map[string]cached
}

type cached struct {
	a       AllowedAnswer
	expires time.Time
}

func (c *AllowCache) defaults() {
	if c.AllowTTL == 0 {
		c.AllowTTL = 30 * time.Second
	}
	if c.DenyTTL == 0 {
		c.DenyTTL = 5 * time.Second
	}
	if c.Max == 0 {
		c.Max = 4096
	}
	if c.m == nil {
		c.m = map[string]cached{}
	}
}

// Version moves the cache to a Keys version; a newer one drops every answer.
func (c *AllowCache) Version(v uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.defaults()
	if v > c.version {
		c.version = v
		clear(c.m)
	}
}

// Get returns a kept answer that has not expired.
func (c *AllowCache) Get(id string) (AllowedAnswer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.defaults()
	e, ok := c.m[id]
	if !ok || !c.Now().Before(e.expires) {
		delete(c.m, id)
		return AllowedAnswer{}, false
	}
	return e.a, true
}

// Put keeps an answer unless it was computed under an older Keys version.
func (c *AllowCache) Put(id string, a AllowedAnswer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.defaults()
	switch {
	case a.KeysVersion < c.version:
		return
	case a.KeysVersion > c.version:
		c.version = a.KeysVersion
		clear(c.m)
	}
	ttl := c.DenyTTL
	if a.Allowed {
		ttl = c.AllowTTL
	}
	exp := c.Now().Add(ttl)
	if a.Allowed && !a.Expires.IsZero() && a.Expires.Before(exp) {
		exp = a.Expires
	}
	if _, ok := c.m[id]; !ok && len(c.m) >= c.Max {
		for k := range c.m {
			delete(c.m, k)
			break
		}
	}
	c.m[id] = cached{a, exp}
}

// Dropped lists the peers whose key is no longer in the allowed set: their
// current session is closed and they are removed at once.
func Dropped(peers, allowed []string) []string {
	var out []string
	for _, p := range peers {
		if !slices.Contains(allowed, p) {
			out = append(out, p)
		}
	}
	return out
}
