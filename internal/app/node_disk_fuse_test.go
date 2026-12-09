// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/diskfs"
	"github.com/jay94ks/seafield/internal/nodedisks"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/storage"
)

// The diskfs spec comes from the record alone: copies in number order,
// members in recorded order, and a stopped bundle reads as missing.
func TestFuseSpecFromRecord(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	rec := nodedisks.BundleRecord{Schema: 1, Name: "slow", Backend: "fuse", Mode: "mirror", ID: "0102030405060708090a0b0c0d0e0f10", Allocation: "grow", Operation: "o", At: 1, Members: []nodedisks.BundleMemberRecord{
		{Disk: "sdc", Part: "sdc1", UUID: "u-c", Bytes: 100 << 20, Copy: 2, Dir: dirB},
		{Disk: "sdb", Part: "sdb1", UUID: "u-b", Bytes: 100 << 20, Copy: 1, Dir: dirA},
	}}
	if !rec.Valid() {
		t.Fatal("record")
	}
	spec, err := fuseSpec(rec)
	if err != nil || len(spec.Copies) != 2 || spec.Copies[0][0].Dir != dirA || spec.Copies[1][0].Part != "sdc1" || spec.ID[0] != 1 || spec.ID[15] != 0x10 {
		t.Fatal("spec", spec, err)
	}
	rec.ID = "zz"
	if _, err := fuseSpec(rec); err == nil {
		t.Fatal("bad ID accepted")
	}
	rec.ID = "0102030405060708090a0b0c0d0e0f10"
	rec.Name = "sfc-test-not-running"
	states := fuseBundles([]nodedisks.BundleRecord{rec}, observability.Devices{})
	if len(states) != 1 || states[0].State != "missing" || len(states[0].Members) != 2 || states[0].Members[0].State != "missing" || states[0].Members[0].Size != 100<<20 {
		t.Fatal("states", states)
	}
}

// A failed bundle activation waits before the next try, unless the disks
// changed; a success clears it.
func TestBundleActivationRetry(t *testing.T) {
	d := &nodeDiskRuntime{retries: map[string]activationRetry{}, diskSet: "sdb/S-B"}
	if !d.retryDue("pool") {
		t.Fatal("first try")
	}
	d.retry("pool", errors.New("no"))
	if d.retryDue("pool") {
		t.Fatal("retried at once")
	}
	d.diskSet = "sdb/S-B,sdc/S-C"
	if !d.retryDue("pool") {
		t.Fatal("a new disk should allow a try")
	}
	d.retry("pool", errors.New("no"))
	if d.retries["pool"].wait != 2*time.Minute {
		t.Fatal("backoff", d.retries["pool"].wait)
	}
	d.retry("pool", nil)
	if !d.retryDue("pool") {
		t.Fatal("cleared")
	}
}

// A grow member's pending bytes shrink as regions are written, and a
// partition with less free than that is flagged.
func TestGrowPending(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	rec := nodedisks.BundleRecord{Schema: 1, Name: "slow", Backend: "fuse", Mode: "linear", ID: "0102030405060708090a0b0c0d0e0f10", Allocation: "grow", Operation: "o", At: 1, Members: []nodedisks.BundleMemberRecord{
		{Disk: "sdb", Part: "sdb1", UUID: "u-b", Bytes: 8 << 20, Dir: dirA},
		{Disk: "sdc", Part: "sdc1", UUID: "u-c", Bytes: 8 << 20, Dir: dirB},
	}}
	spec, err := fuseSpec(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := diskfs.Create(spec, true); err != nil {
		t.Fatal(err)
	}
	d, err := diskfs.Open(spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.WriteAt([]byte("x"), 3<<20); err != nil {
		t.Fatal(err)
	}
	d.Close()
	devices := observability.Devices{Disks: []observability.BlockDisk{{Name: "sdb", Parts: []observability.BlockPart{{Name: "sdb1", UUID: "u-b", Space: &observability.BlockSpace{Total: 1 << 30, Available: 4 << 20}}}}}}
	if pending, low := growPending(rec, rec.Members[0], devices); pending != 7<<20 || !low {
		t.Fatal("member a", pending, low)
	}
	if pending, low := growPending(rec, rec.Members[1], devices); pending != 8<<20 || low {
		t.Fatal("member b (no space reading)", pending, low)
	}
}

func TestFuseCopyIndex(t *testing.T) {
	rec := nodedisks.BundleRecord{Members: []nodedisks.BundleMemberRecord{{Copy: 2}, {Copy: 1}, {Copy: 2}, {Copy: 3}}}
	if fuseCopyIndex(rec, 1) != 0 || fuseCopyIndex(rec, 2) != 1 || fuseCopyIndex(rec, 3) != 2 || fuseCopyIndex(rec, 4) != -1 {
		t.Fatal("copy index")
	}
}

// An unbundled member that was away is cleared only when the same disk
// (serial, PV UUID) comes back still labelled; other cases drop the entry.
func TestOrphanPVEntries(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "mounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pvs := `{"report":[{"pv":[{"pv_name":"/dev/sdc","vg_name":"sfc-t1","pv_uuid":"pv-other"}]}]}`
	d := &nodeDiskRuntime{db: db, lvm: nodedisks.LVM{Run: func(_ context.Context, args ...string) ([]byte, error) { return []byte(pvs), nil }}}
	away := orphanPV{Schema: 1, Bundle: "t1", Serial: "S-AWAY", PVUUID: "pv-a", At: 1}
	formatted := orphanPV{Schema: 1, Bundle: "t1", Serial: "S-B", PVUUID: "pv-b", At: 1}
	other := orphanPV{Schema: 1, Bundle: "t1", WWN: "naa.c", PVUUID: "pv-c", At: 1}
	if err := db.Write(map[string][]byte{away.key(): diskJSON(away), formatted.key(): diskJSON(formatted), other.key(): diskJSON(other)}); err != nil {
		t.Fatal(err)
	}
	inv := observability.Devices{Disks: []observability.BlockDisk{
		{Name: "sdb", Serial: "S-B", Class: "unused", Parts: []observability.BlockPart{{Name: "sdb1", Filesystem: "ext4"}}},
		{Name: "sdc", WWN: "naa.c", Class: "unused", Parts: []observability.BlockPart{{Name: "sdc", Filesystem: "LVM2_member"}}},
	}}
	orphans, err := d.orphanPVs()
	if err != nil || len(orphans) != 3 {
		t.Fatal(orphans, err)
	}
	d.clearOrphanPVs(context.Background(), orphans, inv)
	left, err := d.orphanPVs()
	if err != nil || len(left) != 1 || left[0].Serial != "S-AWAY" {
		t.Fatal("left", left, err)
	}
}

// A recorded disk that came back under another kernel name keeps its
// record's names current.
func TestMountRecordFollowsNewName(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "mounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := &nodeDiskRuntime{db: db, warned: map[string]string{}}
	rec := nodedisks.Record{Schema: 1, UUID: "u-1", Path: "/var/lib/sfc-disks/sdd1", Disk: "sdd", Part: "sdd1", Serial: "S-1", Operation: "o", At: 1}
	if err := db.Write(map[string][]byte{"mount/u-1": diskJSON(rec)}); err != nil {
		t.Fatal(err)
	}
	inv := observability.Devices{Disks: []observability.BlockDisk{{Name: "sdb", Serial: "S-1", Class: "additional", Parts: []observability.BlockPart{{Name: "sdb1", Filesystem: "ext4", UUID: "u-1", Mounts: []string{rec.Path}}}}}}
	(&Runtime{}).mountNodeDiskRecords(d, []nodedisks.Record{rec}, inv)
	got, err := d.records()
	if err != nil || len(got) != 1 || got[0].Disk != "sdb" || got[0].Part != "sdb1" {
		t.Fatal("record", got, err)
	}
}

// A fuse member whose partition left the inventory reads missing at once.
func TestFuseMemberGoneFromInventory(t *testing.T) {
	rec := nodedisks.BundleRecord{Schema: 1, Name: "sfc-test-not-running", Backend: "fuse", Mode: "mirror", ID: "0102030405060708090a0b0c0d0e0f10", Allocation: "grow", Operation: "o", At: 1, Members: []nodedisks.BundleMemberRecord{
		{Disk: "sdc", Part: "sdc1", UUID: "u-c", Bytes: 100 << 20, Copy: 1, Dir: t.TempDir()},
		{Disk: "sdd", Part: "sdd1", UUID: "u-d", Bytes: 100 << 20, Copy: 2, Dir: t.TempDir()},
	}}
	inv := observability.Devices{Disks: []observability.BlockDisk{{Name: "sdb", Parts: []observability.BlockPart{{Name: "sdb1", UUID: "u-c"}}}, {Name: "sdd", Parts: []observability.BlockPart{{Name: "sdd1", UUID: "other"}}}}}
	b := fuseBundles([]nodedisks.BundleRecord{rec}, inv)[0]
	if m := b.Members[0]; m.Disk != "sdb" || m.Part != "sdb1" || m.NameReused {
		t.Fatalf("renamed member %+v", m)
	}
	if m := b.Members[1]; m.State != "missing" || !m.NameReused {
		t.Fatalf("gone member %+v", m)
	}
}

// A fuse bundle record follows its members' current partition names.
func TestFuseMembersRenamed(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "mounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := &nodeDiskRuntime{db: db}
	rec := nodedisks.BundleRecord{Schema: 1, Name: "slow", Backend: "fuse", Mode: "mirror", ID: "0102030405060708090a0b0c0d0e0f10", Allocation: "grow", Operation: "o", At: 1, Members: []nodedisks.BundleMemberRecord{
		{Disk: "sdc", Part: "sdc1", UUID: "u-c", Bytes: 100 << 20, Copy: 1, Dir: "/srv/c/.sfc-disks/slow"},
		{Disk: "sdd", Part: "sdd1", UUID: "u-d", Bytes: 100 << 20, Copy: 2, Dir: "/srv/d/.sfc-disks/slow"},
	}}
	inv := observability.Devices{Disks: []observability.BlockDisk{{Name: "sdb", Parts: []observability.BlockPart{{Name: "sdb1", UUID: "u-d"}}}}}
	d.renameFuseMembers(&rec, inv)
	got, err := d.bundles()
	if err != nil || len(got) != 1 || got[0].Members[1].Disk != "sdb" || got[0].Members[1].Part != "sdb1" || got[0].Members[0].Disk != "sdc" {
		t.Fatal("renamed", got, err)
	}
}
