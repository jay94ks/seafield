// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// set-clock-skew is a catalog action: a system administrator sets the
// window with the policy CAS, within 5s–300s; the FSM then judges with the
// committed window (Policy.ClockSkew).
func TestClockSkewPolicyCommitted(t *testing.T) {
	f := newNodeStorageFixture(t)
	if f.p.ClockSkew(f.s) != access.ClockSkewDefaultSeconds {
		t.Fatal(f.p.ClockSkew(f.s))
	}
	f.apply("manager", ClockSkewAction, 0, ClockSkewChange{Seconds: 90}, state.Forbidden)
	f.apply("admin", ClockSkewAction, 0, ClockSkewChange{Seconds: 301}, state.Invalid)
	f.apply("admin", ClockSkewAction, 0, ClockSkewChange{Seconds: 90}, state.Applied)
	if f.p.ClockSkew(f.s) != 90 {
		t.Fatal(f.p.ClockSkew(f.s))
	}
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.apply("admin", ClockSkewAction, 0, ClockSkewChange{Seconds: 30}, state.ConditionFailed)
	f.apply("admin", ClockSkewAction, c.Clock().Revision, ClockSkewChange{Seconds: 30}, state.Applied)
	if f.p.ClockSkew(f.s) != 30 {
		t.Fatal(f.p.ClockSkew(f.s))
	}
	if CommandKey(ClockSkewAction) != CatalogKey {
		t.Fatal(CommandKey(ClockSkewAction))
	}
}
