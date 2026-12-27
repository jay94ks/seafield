// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestAttachVolumeUsage(t *testing.T) {
	const now = uint64(10_000_000)
	row := func() []VolumeView {
		return []VolumeView{{Key: "t/@tenant/a", Owner: volumes.Owner{Node: "node-a"}, NativeBinding: [32]byte{1}}, {Key: "t/@tenant/b", Owner: volumes.Owner{Node: "node-a"}}}
	}
	report := func(node, key string, binding byte, at, scanned uint64) observability.Report {
		return observability.Report{Node: node, At: at, Volume: &observability.VolumeUsage{Key: key, Binding: [32]byte{binding}, AllocatedBytes: 8192, ScannedAt: scanned}}
	}
	rows := row()
	AttachVolumeUsage(rows, []observability.Report{report("node-a", "t/@tenant/a", 1, now, now-1000), report("node-a", "t/@tenant/b", 0, now, now)}, now)
	if rows[0].UsedBytes == nil || *rows[0].UsedBytes != 8192 || rows[0].UsageObservedAt != now-1000 {
		t.Fatalf("matched row %+v", rows[0])
	}
	if rows[1].UsedBytes != nil {
		t.Fatalf("row without a native binding got usage %+v", rows[1])
	}
	for name, r := range map[string]observability.Report{
		"other node":    report("node-b", "t/@tenant/a", 1, now, now),
		"other binding": report("node-a", "t/@tenant/a", 2, now, now),
		"stale owner":   report("node-a", "t/@tenant/a", 1, now-observability.MaxAge-1, now-observability.MaxAge-1),
		"old scan":      report("node-a", "t/@tenant/a", 1, now, now-observability.VolumeUsageMaxAge-1),
		"future scan":   report("node-a", "t/@tenant/a", 1, now, now+access.ClockSkewDefaultSeconds*1000+1),
	} {
		rows := row()
		AttachVolumeUsage(rows, []observability.Report{r}, now)
		if rows[0].UsedBytes != nil {
			t.Fatalf("%s: usage attached %+v", name, rows[0])
		}
	}
	rows = row()
	newer := report("node-a", "t/@tenant/a", 1, now, now-10)
	newer.Volume.AllocatedBytes = 512
	AttachVolumeUsage(rows, []observability.Report{newer, report("node-a", "t/@tenant/a", 1, now, now-20)}, now)
	if *rows[0].UsedBytes != 512 {
		t.Fatalf("newest scan not kept %+v", rows[0])
	}
}

// The owner's own host report says why a Restoring archive waits; an owner with
// no fresh host report is shown as silent, never with an invented reason, and
// rows that are not Restoring are left alone.
func TestAttachArchiveWaits(t *testing.T) {
	now := uint64(time.Now().UnixMilli())
	scope := volumes.Scope{Tenant: "t1"}
	rows := func() []VolumeArchiveView {
		return []VolumeArchiveView{
			{Scope: scope, ID: "a-1", Node: "node-a", Phase: "Restoring"},
			{Scope: scope, ID: "a-2", Node: "node-b", Phase: "Restoring"},
			{Scope: scope, ID: "a-3", Node: "node-a", Phase: "Restoring"},
			{Scope: scope, ID: "a-4", Node: "node-a", Phase: "Archived"},
		}
	}
	host := func(node string, at uint64, waits ...observability.ArchiveWait) observability.Report {
		return observability.Report{Node: node, At: at, Host: &observability.Host{ArchiveWaits: waits}}
	}
	got := rows()
	AttachArchiveWaits(got, []observability.Report{host("node-a", now, observability.ArchiveWait{Tenant: "t1", ID: "a-1", Code: "ARCHIVE_KEY_MISSING"}), host("node-b", now-10*60*1000)}, now)
	want := []string{"ARCHIVE_KEY_MISSING", ArchiveOwnerSilent, "", ""}
	for i, w := range want {
		if got[i].Waiting != w {
			t.Errorf("row %s: waiting %q, want %q", got[i].ID, got[i].Waiting, w)
		}
	}
}
