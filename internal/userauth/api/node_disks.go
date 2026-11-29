// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// NodeDiskMethod formats, mounts or unmounts one additional disk of a
// server, or reads such an operation back (Action status). A system
// administrator only; it never goes through Raft
// (devel/proposals/node-disk-management.md §4.2).
var NodeDiskMethod = Method[control.NodeDiskOp, control.NodeDiskResult]{Name: "node-disk"}
