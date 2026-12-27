// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestSetVPSCreateTimeout(t *testing.T) {
	f := newNodeStorageFixture(t)
	if wait, err := f.p.VPSCreateWait(f.s); err != nil || wait != 10*time.Minute {
		t.Fatal("the default is 10 minutes", wait, err)
	}
	own, err := commandFeatures(UserOperation{Change: Change{Action: VPSCreateTimeoutAction}})
	if err != nil || own.Empty() {
		t.Fatal("set-vps-create-timeout names no feature", own, err)
	}
	change := access.VPSPolicyChange{CreateMinutes: 45}
	// A build that lacks the feature cannot commit it.
	f.apply("admin", VPSCreateTimeoutAction, 0, change, state.Forbidden)
	f.features = own
	f.apply("manager", VPSCreateTimeoutAction, 0, change, state.Forbidden)
	before := f.s
	command := f.apply("admin", VPSCreateTimeoutAction, 0, change, state.Applied)
	if wait, err := f.p.VPSCreateWait(f.s); err != nil || wait != 45*time.Minute {
		t.Fatal("not set", wait, err)
	}
	events, err := f.p.ProjectEvents(before, f.s, command, state.Result{Code: state.Applied, Index: f.s.Index()})
	if err != nil || len(events) != 1 || events[0].Kind != "vps-create-timeout-changed" {
		t.Fatal("event", events, err)
	}
	f.apply("admin", VPSCreateTimeoutAction, 0, change, state.ConditionFailed)
}

// A catalog that cannot be read answers no wait, so that the leader's round
// does nothing with it instead of counting the default.
func TestVPSCreateWaitUnreadCatalog(t *testing.T) {
	f := newNodeStorageFixture(t)
	if wait, err := f.p.VPSCreateWait(state.State{}); err == nil || wait != 0 {
		t.Fatal("no catalog answered a wait", wait, err)
	}
}
