// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync"

	"github.com/jay94ks/seafield/internal/reconcile"
)

// volumeState is the volume backup, restore and move part of the Runtime
// (R18 S7). Its zero value is ready.
type volumeState struct {
	usageMu  sync.Mutex
	sourceMu sync.Mutex
	// moveTargetMu joins prepare/restore/final cleanup of original moves.
	moveTargetMu sync.Mutex
	backups      *backupArtifacts
	restores     *reconcile.Journal
	backupError  error
	// moveCancelLog maps move/side to the last cancel wait line.
	moveCancelLog sync.Map
}
