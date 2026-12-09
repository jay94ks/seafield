// SPDX-License-Identifier: Apache-2.0

package nodedisks

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestDeadMount(t *testing.T) {
	info := strings.Join([]string{
		"30 1 8:1 / / rw - ext4 /dev/sda1 rw",
		"40 30 8:48 / /var/lib/sfc-disks/sdd1 rw - ext4 /dev/sdd1 rw",
		"41 30 8:16 / /var/lib/sfc-disks/sdb rw - ext4 /dev/sdb rw",
		"42 30 0:50 / /var/lib/sfc-disks/tmp rw - tmpfs tmpfs rw",
	}, "\n")
	inv := inventory()
	for path, want := range map[string]bool{
		"/var/lib/sfc-disks/sdd1": true,  // its device is gone
		"/var/lib/sfc-disks/sdb":  false, // sdb is present and mounted there
		"/var/lib/sfc-disks/tmp":  false, // not ext4
		"/var/lib/sfc-disks/none": false,
		"/":                       false,
	} {
		if got := deadMount(strings.NewReader(info), path, inv); got != want {
			t.Errorf("%s: got %v want %v", path, got, want)
		}
	}
}

func TestUnmountAndForgetOfAPulledDisk(t *testing.T) {
	inv := inventory()
	records := []Record{
		{Schema: 1, UUID: "u-gone", Path: "/var/lib/sfc-disks/sdx1", Disk: "sdx", Part: "sdx1", Operation: "op-1", At: 1},
		{Schema: 1, UUID: "u-bundle", Path: "/var/lib/sfc-disks/b1", Disk: "loop3", Part: "loop3", Operation: "op-1", At: 1, Bundle: "b1"},
	}
	// The disk is gone: unmount drops the record like forget.
	plan, err := Check(control.NodeDiskOp{Operation: "o", Node: "n", Action: "unmount", Disk: "sdx", Part: "sdx1", UUID: "u-gone"}, inv, nil, records, "")
	if err != nil || !plan.Gone || plan.Record == nil || plan.Path != "/var/lib/sfc-disks/sdx1" {
		t.Fatal("gone unmount", plan, err)
	}
	// Without a UUID the recorded names find it.
	if plan, err = Check(control.NodeDiskOp{Operation: "o", Node: "n", Action: "unmount", Disk: "sdx", Part: "sdx1"}, inv, nil, records, ""); err != nil || !plan.Gone {
		t.Fatal("gone unmount by name", plan, err)
	}
	// A storage root on it is still refused.
	if _, err = Check(control.NodeDiskOp{Operation: "o", Node: "n", Action: "unmount", Disk: "sdx", Part: "sdx1", UUID: "u-gone"}, inv, []string{"/var/lib/sfc-disks/sdx1/r"}, records, ""); code(err) != "storage-root" {
		t.Fatal("gone unmount under a root", err)
	}
	// A bundle's own filesystem is unbundled instead.
	if _, err = Check(control.NodeDiskOp{Operation: "o", Node: "n", Action: "unmount", Disk: "loop3", Part: "loop3", UUID: "u-bundle"}, inv, nil, records, ""); code(err) != "busy" {
		t.Fatal("gone bundle unmount", err)
	}
	// No record and no disk: not found as before.
	if _, err = Check(control.NodeDiskOp{Operation: "o", Node: "n", Action: "unmount", Disk: "sdy", Part: "sdy1"}, inv, nil, records, ""); code(err) != "not-found" {
		t.Fatal("unknown unmount", err)
	}
	// Forget finds the record by UUID even when the names it was made with
	// now belong to another disk.
	if plan, err = Check(control.NodeDiskOp{Operation: "o", Node: "n", Action: "forget", Disk: "sdc", Part: "sdc1", UUID: "u-gone"}, inv, nil, records, ""); err != nil || plan.Record == nil || plan.Record.UUID != "u-gone" {
		t.Fatal("forget by uuid", plan, err)
	}
}
