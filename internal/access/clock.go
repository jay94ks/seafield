// SPDX-License-Identifier: Apache-2.0

package access

import "sync/atomic"

// Clock skew window (devel/design/clock-skew.md). Every time one machine
// stamps and another checks (a session's issue time, a signed request, a
// grant, a report) may differ from the checker's clock by at most the
// cluster's window, in either direction, and is refused beyond it with the
// cause and the difference. The window also absorbs delivery delay when
// traffic spikes, which is why the default is a whole minute. It is a
// cluster policy (ClockPolicy) so a cluster on an unusual network can widen
// or narrow it within ClockSkewMinSeconds–ClockSkewMaxSeconds.
const (
	ClockSkewDefaultSeconds = 60
	ClockSkewMinSeconds     = 5
	ClockSkewMaxSeconds     = 300
)

// ClockPolicy is committed alongside users, like NodeCLIPolicy. Revision is
// the catalog ordinal of the last explicit change; an absent policy is the
// default window.
type ClockPolicy struct {
	Revision    uint64
	SkewSeconds int64 `json:"skew_seconds"`
}

// ValidClockSkew reports whether seconds is a window a cluster may choose.
func ValidClockSkew(seconds int64) bool {
	return seconds >= ClockSkewMinSeconds && seconds <= ClockSkewMaxSeconds
}

// ClockSkew is the committed window of c. The FSM and every check that
// reads a committed state use it; code without a state uses the process's
// ClockSkew().
func (c Catalog) ClockSkew() int64 {
	if c.clock.Revision == 0 {
		return ClockSkewDefaultSeconds
	}
	return c.clock.SkewSeconds
}

// Clock is the stored policy; Revision 0 means none was ever set.
func (c Catalog) Clock() ClockPolicy { return c.clock }

// SetClockSkew changes the window. Only a system administrator may, with
// the policy's own CAS (expected is the policy revision, 0 before the
// first change).
func (c Catalog) SetClockSkew(actor string, expected uint64, seconds int64) (Catalog, error) {
	if !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	if !ValidClockSkew(seconds) {
		return c, ErrInvalid
	}
	if c.clock.Revision != expected {
		return c, ErrConflict
	}
	if c.clock.Revision != 0 && c.clock.SkewSeconds == seconds {
		return c, nil
	}
	n, err := c.clone()
	if err != nil {
		return c, err
	}
	n.clock = ClockPolicy{Revision: n.revision, SkewSeconds: seconds}
	return n, nil
}

var processSkew atomic.Int64

func init() { processSkew.Store(ClockSkewDefaultSeconds) }

// ClockSkew is this process's window: sfcd keeps it at the committed
// catalog's (SetProcessClockSkew on every published state), sfcli at what
// its server last said. Code inside the FSM must not read it; it passes
// the catalog's window instead (the *Within helpers).
func ClockSkew() int64 { return processSkew.Load() }

// SetProcessClockSkew sets ClockSkew; a value outside the allowed range is
// ignored.
func SetProcessClockSkew(seconds int64) {
	if ValidClockSkew(seconds) {
		processSkew.Store(seconds)
	}
}
