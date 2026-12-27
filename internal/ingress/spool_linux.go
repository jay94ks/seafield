// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"os"

	"golang.org/x/sys/unix"
)

func freeBytes(f *os.File) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

// writeBack starts writing the pages out, so they do not gather as dirty
// memory in the daemon's memory bound.
func writeBack(f *os.File, at int64, n int) {
	_ = unix.SyncFileRange(int(f.Fd()), at, int64(n), unix.SYNC_FILE_RANGE_WRITE)
}

// dropCache lets the pages of bytes already taken leave memory.
func dropCache(f *os.File, at int64, n int) {
	_ = unix.Fadvise(int(f.Fd()), at, int64(n), unix.FADV_DONTNEED)
}
