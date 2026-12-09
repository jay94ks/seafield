// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// A node with only a node-wide data store budget (the tenant has none of
// its own) on real sfcd: a data store without a size is stopped before
// signing with VOLUME_SIZE_REQUIRED, and one with a size shares the
// node-wide budget and is created (the lab "someone changed it" report).
func TestRealServerVolumeNodeBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 2)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	realShop(t, c)
	c.Change(0, "budget-node", "set-volume-backup-limit", 0, control.VolumeBackupLimit{Tenant: "", Node: "node-0", Bytes: 1 << 20, Count: 1, StagingBytes: 1 << 20, StagingCount: 1, Original: &control.OriginalVolumeLimit{Bytes: 4 << 20, Count: 3}})
	body := map[string]any{"opId": op(), "kind": "managed", "name": "media", "app": "web", "node": "node-0", "uid": 1000, "gid": 1000}
	c.Wait("node budget seen", func() bool {
		code, out := f.do("POST", "/api/v1/t/shop/volumes", body)
		return code == 422 && errCode(out) == "VOLUME_SIZE_REQUIRED"
	})
	body["capacityBytes"] = 1 << 20
	body["opId"] = op()
	if code, out := f.do("POST", "/api/v1/t/shop/volumes", body); opState(t, code, out) != "applied" {
		t.Fatalf("sized on the node-wide budget: %d %v", code, out)
	}
}

// sfcd's create admission fails with a bare ConditionFailed; the op names
// the data store reasons instead of the generic conflict.
func TestVolumeCreateRefusedCode(t *testing.T) {
	for action, want := range map[string]string{sfc.ActionBeginVolumeCreate: "VOLUME_CREATE_REFUSED", sfc.ActionRegisterFixedVolume: "VOLUME_CREATE_REFUSED", sfc.ActionDeleteVolume: ""} {
		o := &store.Op{Action: action}
		setResult(o, sfc.Result{Code: sfc.ResultConditionFailed})
		if o.State != store.OpFailed || o.ErrorCode != want {
			t.Errorf("%s: %s %q", action, o.State, o.ErrorCode)
		}
	}
}
