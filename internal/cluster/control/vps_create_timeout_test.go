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
	if f.p.VPSCreateWait(f.s) != 10*time.Minute {
		t.Fatal("the default is 10 minutes")
	}
	change := access.VPSPolicyChange{CreateMinutes: 45}
	f.apply("manager", VPSCreateTimeoutAction, 0, change, state.Forbidden)
	before := f.s
	command := f.apply("admin", VPSCreateTimeoutAction, 0, change, state.Applied)
	if f.p.VPSCreateWait(f.s) != 45*time.Minute {
		t.Fatal("not set")
	}
	events, err := f.p.ProjectEvents(before, f.s, command, state.Result{Code: state.Applied, Index: f.s.Index()})
	if err != nil || len(events) != 1 || events[0].Kind != "vps-create-timeout-changed" {
		t.Fatal("event", events, err)
	}
	f.apply("admin", VPSCreateTimeoutAction, 0, change, state.ConditionFailed)
}
