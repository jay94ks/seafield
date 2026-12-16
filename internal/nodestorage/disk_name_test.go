// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"errors"
	"testing"
)

func TestSplitDiskPath(t *testing.T) {
	for p, want := range map[string][3]string{
		"disk2:/data":      {"disk2", "/data", "y"},
		"disk2:":           {"disk2", "", "y"},
		"my-disk_1:/a/b/c": {"my-disk_1", "/a/b/c", "y"},
		"/mnt/data":        {"", "", ""},
		"/mnt/a:b":         {"", "", ""},
		"disk2:/":          {"", "", ""},
		"disk2:data":       {"", "", ""},
		"disk2:/a/../b":    {"", "", ""},
		"disk2:/a/":        {"", "", ""},
		"Disk2:/a":         {"", "", ""},
		":/a":              {"", "", ""},
		"disk2:/a\nb":      {"", "", ""},
	} {
		name, rest, ok := SplitDiskPath(p)
		if ok != (want[2] == "y") || name != want[0] || rest != want[1] {
			t.Fatal(p, name, rest, ok)
		}
		if cleanPath(p) != (want[2] == "y" || p == "/mnt/data" || p == "/mnt/a:b") {
			t.Fatal("declared path check", p)
		}
	}
}

func TestDeclaredDiskPathsCompareAsText(t *testing.T) {
	if !within("disk2:", "disk2:/data") || !within("disk2:/data", "disk2:/data/x") || within("disk2:/data", "disk2:/database") || within("disk2:/a", "disk3:/a") {
		t.Fatal("within on declared disk paths")
	}
}

func TestResolveRootPathFollowsTheDisk(t *testing.T) {
	t.Cleanup(func() { SetDiskLookup(nil) })
	if p, err := ResolveRootPath("/mnt/hdd"); err != nil || p != "/mnt/hdd" {
		t.Fatal("an absolute path is unchanged", p, err)
	}
	// No lookup installed: a named disk is missing, which is no verdict on the path.
	if _, err := ResolveRootPath("disk2:/data"); !errors.Is(err, ErrDiskMissing) {
		t.Fatal(err)
	}
	mount := "/var/lib/sfc-disks/disk2"
	SetDiskLookup(func(name string) (string, bool) { return mount, name == "disk2" })
	for in, want := range map[string]string{"disk2:/data": mount + "/data", "disk2:": mount, "disk2:/a/b": mount + "/a/b"} {
		if p, err := ResolveRootPath(in); err != nil || p != want {
			t.Fatal(in, p, err)
		}
	}
	if _, err := ResolveRootPath("disk9:/data"); !errors.Is(err, ErrDiskMissing) {
		t.Fatal("an unknown name must be missing", err)
	}
	// A remount moves the root with the name; the declared text did not change.
	mount = "/srv/moved"
	if p, err := ResolveRootPath("disk2:/data"); err != nil || p != "/srv/moved/data" {
		t.Fatal(p, err)
	}
	// Never "/" and never a relative mount.
	SetDiskLookup(func(string) (string, bool) { return "/", true })
	if _, err := ResolveRootPath("disk2:/data"); !errors.Is(err, ErrDiskMissing) {
		t.Fatal("a lookup that answers / is refused")
	}
	if errors.Is(ErrDiskMissing, ErrStorage) {
		t.Fatal("a missing disk is not a storage conflict")
	}
}
