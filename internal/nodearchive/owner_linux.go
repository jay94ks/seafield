// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"os"
	"syscall"
)

// ownerOf is the owner and the device of a file.
func ownerOf(fi os.FileInfo) (uid, gid int, dev uint64) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid), int(st.Gid), uint64(st.Dev)
	}
	return 0, 0, 0
}
