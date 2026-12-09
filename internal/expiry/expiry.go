// SPDX-License-Identifier: Apache-2.0

// Package expiry is the common contract for anything sfcd puts somewhere
// for a limited time (Jay 2026-12-02 21:29 KST): it has a maximum life,
// it is destroyed once that life is reached, and work that still needs it
// extends it before then. sfcd keeps the time itself; it never leans on
// the expiry support of the place the thing sits in (an sshd option, a
// vendor's TTL), whose behaviour differs between versions.
package expiry

import "time"

// Expiry is when a thing stops being valid and how far one extension
// reaches. The zero Expiry is already expired.
type Expiry struct {
	Life  time.Duration // the maximum life, from creation or the last extension
	Until time.Time     // the thing must be destroyed at or after this time
}

// New starts an Expiry of life at now.
func New(now time.Time, life time.Duration) Expiry {
	return Expiry{Life: life, Until: now.Add(life)}
}

// Expired reports whether the thing must be destroyed at now.
func (e Expiry) Expired(now time.Time) bool { return !now.Before(e.Until) }

// Extend moves Until to now plus Life; an Expiry already expired is not
// extended (its thing is destroyed and a new one is made instead).
func (e Expiry) Extend(now time.Time) (Expiry, bool) {
	if e.Expired(now) {
		return e, false
	}
	e.Until = now.Add(e.Life)
	return e, true
}
