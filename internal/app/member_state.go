// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"

	"github.com/jay94ks/seafield/internal/sfcp"
)

// memberState is the cluster membership part of the Runtime (R18 S7). Its
// zero value is ready.
type memberState struct {
	// mu serializes Raft membership changes (join, abort, removal and the
	// configuration sync).
	mu sync.Mutex
	// joinSeeds are the current members a joining node learned from its
	// pinned source before its own state replicated (see addJoinSeeds).
	// Runtime.mu guards it, not mu.
	joinSeeds map[sfcp.Identity]sfcp.Peer
}
