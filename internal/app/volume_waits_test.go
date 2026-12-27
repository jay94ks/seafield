// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"

	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestVolumeWaitRows(t *testing.T) {
	waits := []volumes.DiskWait{
		{Scope: volumes.Scope{Tenant: "mnn", ID: "v4"}, Source: "/state/mounts/a", Name: "sfc-a"},
		{Scope: volumes.Scope{Tenant: "mnn", ID: "v5"}, Source: "/state/mounts/b", Name: "sfc-b", Back: true},
		{Scope: volumes.Scope{Tenant: "other", ID: "v6"}, Source: "/state/mounts/c", Name: "sfc-c"},
	}
	task := func(key string, mounts ...container.MountPoint) container.Summary {
		return container.Summary{Labels: map[string]string{"org.sfc.key": key}, Mounts: mounts}
	}
	got := volumeWaitRows(waits, []container.Summary{
		task("workload/task/mnn/ex/web/0", container.MountPoint{Type: mount.TypeBind, Source: "/state/mounts/a"}, container.MountPoint{Type: mount.TypeVolume, Name: "sfc-b"}, container.MountPoint{Type: mount.TypeBind, Source: "/state/mounts/c"}),
		task("workload/task/mnn/noa/web/0", container.MountPoint{Type: mount.TypeBind, Source: "/srv/x"}),
		task("", container.MountPoint{Type: mount.TypeBind, Source: "/state/mounts/a"}),
	})
	want := []observability.VolumeWait{
		{Tenant: "mnn", App: "ex", Task: "web/0", Volume: "v4", Code: observability.VolumeRemoved},
		{Tenant: "mnn", App: "ex", Task: "web/0", Volume: "v5", Code: observability.VolumeBack},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("rows = %+v", got)
	}
}

func TestStorageRootCause(t *testing.T) {
	err := &stepError{name: "node-storage", err: errors.Join(&rootFailure{root: "e3", err: errors.New("x")})}
	got := failureCauses(err)
	if len(got) != 1 || got[0] != (observability.Cause{Step: "node-storage", Code: observability.CodeStorageRootUnavailable, Task: "e3"}) {
		t.Fatalf("causes = %+v", got)
	}
}

func TestReportableVolumeWaits(t *testing.T) {
	good := observability.VolumeWait{Tenant: "mnn", App: "ex", Task: "web", Volume: "v4", Code: observability.VolumeRemoved}
	bad := good
	bad.App = "Not An ID"
	got := reportableVolumeWaits([]observability.VolumeWait{bad, good, good, {}})
	if len(got) != 1 || got[0] != good {
		t.Fatalf("rows = %+v", got)
	}
}
