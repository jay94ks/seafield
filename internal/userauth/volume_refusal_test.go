// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A VolumeNative refusal after the tenant read was allowed says why; a
// permission refusal says nothing, also at the newer read.
func TestVolumeRefusals(t *testing.T) {
	v := control.VolumeSelector{App: "app", ID: "data"}
	reason := func(f func(context.Context)) *api.Refusal {
		ctx, h := withRefusals(context.Background())
		f(ctx)
		return h.r
	}
	for err, want := range map[error]string{control.ErrNoSuchVolume: api.RefuseNotFound, control.ErrVolumeOwnerNotReady: api.RefuseNotRunning, access.ErrDenied: ""} {
		r := reason(func(ctx context.Context) { volumeRefusal(ctx, err, "tenant", v) })
		if want == "" && r != nil || want != "" && (r == nil || r.Code != want || r.Target.Name != "app/data") {
			t.Fatal(err, r)
		}
	}
	if r := reason(func(ctx context.Context) { volumeChanged(ctx, nil, "tenant", v) }); r == nil || r.Code != api.RefuseRecordChanged {
		t.Fatal("changed", r)
	}
	if r := reason(func(ctx context.Context) { volumeChanged(ctx, control.ErrNoSuchVolume, "tenant", v) }); r == nil || r.Code != api.RefuseRecordChanged {
		t.Fatal("deleted meanwhile", r)
	}
	if r := reason(func(ctx context.Context) { volumeChanged(ctx, access.ErrDenied, "tenant", v) }); r != nil {
		t.Fatal("permission at the newer read", r)
	}
}
