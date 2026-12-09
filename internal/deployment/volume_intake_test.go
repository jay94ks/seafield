// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// A new managed Volume is refused when the deployment is accepted, naming the
// missing x-sfc key or the node's storage limit, not later at the volume step.
func TestVolumeIntakeNamesMissingKeyAndLimit(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	ctx.Volumes = map[string]volumes.State{}
	asked := ""
	ctx.VolumeIntake = func(node string, owner [32]byte, bytes uint64) string {
		asked = node
		if bytes == 0 {
			return "VOLUME_SIZE_REQUIRED"
		}
		return ""
	}
	_, e := Compile(smallCompose(t), f.c, ctx)
	if e == nil || !strings.Contains(e.Error(), "VOLUME_X_SFC_REQUIRED") || !strings.Contains(e.Error(), "volumes.mysql-data.x-sfc.uid") {
		t.Fatal("missing uid not named", e)
	}
	c := smallCompose(t)
	v := c.Volumes["mysql-data"]
	v.Sfc.UID, v.Sfc.GID, v.Sfc.Mode = 999, 999, "0770"
	c.Volumes["mysql-data"] = v
	_, e = Compile(c, f.c, ctx)
	if e == nil || !strings.Contains(e.Error(), "VOLUME_SIZE_REQUIRED") || !strings.Contains(e.Error(), "node node-b") || asked != "node-b" {
		t.Fatal("limit refusal lost its code or node", e)
	}
	v.Sfc.Capacity = 1 << 20
	c.Volumes["mysql-data"] = v
	if _, e = Compile(c, f.c, ctx); e != nil {
		t.Fatal("complete volume refused", e)
	}
	// Without the intake hook (a replayed reducer) the plan is unchanged.
	ctx.VolumeIntake = nil
	if _, e = Compile(smallCompose(t), f.c, ctx); e != nil {
		t.Fatal("replay verdict changed", e)
	}
}
