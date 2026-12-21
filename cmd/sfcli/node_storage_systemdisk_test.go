// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestOnSystemDiskIgnoresTheRootMount(t *testing.T) {
	mounts := []string{"/", "/mnt/media", "/srv/sfc/data1"}
	for path, want := range map[string]bool{
		"/srv/sfc/x":         true,
		"/mnt/media":         false,
		"/mnt/media/sfc":     false,
		"/mnt/media2/x":      true, // a name prefix is not a mount
		"/srv/sfc/data1/sub": false,
		"/home/data":         true,
	} {
		if got := onSystemDisk(path, mounts); got != want {
			t.Errorf("%s: %v want %v", path, got, want)
		}
	}
}
