//go:build linux

// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"errors"
	"testing"
	"time"
)

func TestSameDiskTakesARemountedDiskAndRefusesASecondCopy(t *testing.T) {
	original := Directory{Filesystem: "ext4", FilesystemPath: "/v", UUID: [16]byte{1}, HandleType: 1, Handle: []byte("handle-1"), Inode: 2, DeviceMajor: 8, Boot: [32]byte{1}, Namespace: [32]byte{1}, MountID: 10}
	again := original
	again.DeviceMinor, again.MountID = 16, 20
	devices, found, scans := "sda", error(nil), 0
	saved := copies
	defer func() { copies = saved }()
	copies = &copyChecks{scan: func(_, _ Directory) error { scans++; return found }, devices: func() string { return devices }}

	if err := SameDisk(original, original); err != nil || scans != 0 {
		t.Fatal("the same mount is not looked at", err, scans)
	}
	for range 2 {
		if err := SameDisk(again, original); err != nil || scans != 1 {
			t.Fatal("a remounted disk is taken and looked at once", err, scans)
		}
	}
	devices, found = "sda sdb", ErrSecondCopy
	if err := SameDisk(again, original); !errors.Is(err, ErrSecondCopy) {
		t.Fatal("a copy plugged in later", err)
	}
	if len(copies.rows) != 1 {
		t.Fatal("answers of an older set of devices are kept", len(copies.rows))
	}
	for name, change := range map[string]func(*Directory){
		"another file system":        func(d *Directory) { d.UUID = [16]byte{2} },
		"another directory":          func(d *Directory) { d.Inode = 3 },
		"another mount namespace":    func(d *Directory) { d.Namespace = [32]byte{2} },
		"a folder made in its place": func(d *Directory) { d.Handle = []byte("handle-2") },
	} {
		other := again
		change(&other)
		if err := SameDisk(other, original); !errors.Is(err, ErrStorage) {
			t.Fatal(name, err)
		}
	}
}

func TestADeviceThatHangsHasOneReadOutstanding(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	reads := &deviceReads{wait: 10 * time.Millisecond, read: func(string) ([16]byte, bool, error) {
		started <- struct{}{}
		<-release
		return [16]byte{1}, true, nil
	}}
	for range 3 {
		if _, _, err := reads.get("/dev/sda"); !errors.Is(err, errReadNotDone) {
			t.Fatal(err)
		}
	}
	<-started
	if len(started) != 0 {
		t.Fatal("another read was started beside the stuck one", len(started))
	}
	close(release)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		uuid, ext, err := reads.get("/dev/sda")
		if err == nil && ext && uuid == ([16]byte{1}) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the device is not read again after its read returned", err)
		}
	}
}
