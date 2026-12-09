// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// ClockSkewAction sets the cluster's clock skew window
// (devel/design/clock-skew.md): payload ClockSkewChange, Change.Expected
// the policy revision it was read at (0 before the first change). A catalog
// action, so the window is committed with the accounts it protects.
const ClockSkewAction = "set-clock-skew"

// ClockSkewChange is the window in seconds, access.ClockSkewMinSeconds to
// access.ClockSkewMaxSeconds.
type ClockSkewChange struct {
	Seconds int64 `json:"seconds"`
}

// ClockSkew is the committed window of s. The FSM uses it for every check
// of a time another machine stamped, so a replay judges each entry with the
// window committed before it; code outside the FSM uses access.ClockSkew(),
// which sfcd keeps at this value.
func (p Policy) ClockSkew(s state.State) int64 {
	c, found, err := p.storedCatalog(s)
	if err != nil || !found {
		return access.ClockSkewDefaultSeconds
	}
	return c.ClockSkew()
}
