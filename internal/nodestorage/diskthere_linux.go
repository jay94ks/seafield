//go:build linux

// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// DiskThere reports that the directory at path still holds original's data on
// a device that is there. It only reads; a dead disk can make it hang.
func DiskThere(path string, original Directory) bool {
	h, err := OpenDirectory(path)
	if err != nil {
		return false
	}
	defer h.Close()
	current := h.Identity()
	if !current.SameData(original) {
		return false
	}
	// A disk pulled while mounted still opens from cache, but its device is
	// gone or has no size.
	var st unix.Stat_t
	entry := filepath.Join("/sys/dev/block", strconv.FormatUint(uint64(current.DeviceMajor), 10)+":"+strconv.FormatUint(uint64(current.DeviceMinor), 10))
	if unix.Stat(entry, &st) != nil {
		return false
	}
	size, err := os.ReadFile(filepath.Join(entry, "size"))
	return err == nil && strings.TrimSpace(string(size)) != "0"
}
