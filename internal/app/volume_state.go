// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"path/filepath"
	"sync"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodestorage"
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

// openVolumeBackups opens the backup artifacts and the restore journal under
// stateDir/workload and checks the journal.
func (r *Runtime) openVolumeBackups(stateDir string) (err error) {
	r.volume.backups, err = openBackupArtifacts(filepath.Join(stateDir, "workload", "backups"), r.controlPolicy.Cluster, r.Identity.Public, runtimeBackupBackend{r}, runtimeMoveBackend{r})
	if err != nil {
		return err
	}
	r.volume.backups.reserved = r.backupStoreReserved
	r.volume.restores, err = reconcile.OpenJournal(filepath.Join(stateDir, "workload", "restores.db"))
	if err != nil {
		return err
	}
	r.volume.restores.LogAs(logsub.Volume)
	return r.validateRestoreJournal()
}

// startVolumeBackups starts volumeBackupLoop on r.wg when the backups are open.
func (r *Runtime) startVolumeBackups() {
	if r.volume.backups == nil || r.holdsOff("worker:volume-backups") {
		return
	}
	r.wg.Add(1)
	go func() { defer r.wg.Done(); r.volumeBackupLoop() }()
}

// closeVolumeBackups closes the restore journal, then the backup artifacts.
func (r *Runtime) closeVolumeBackups() error {
	var err error
	if r.volume.restores != nil {
		err = r.volume.restores.Close()
	}
	return errors.Join(err, r.volume.backups.Close())
}

// backupStoreReserved reports whether a node-path backup store path is in or
// over one of this node's committed storage roots. An unreadable state is
// an error: the backup waits for the next pass.
func (r *Runtime) backupStoreReserved(path string) (bool, error) {
	v, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		return false, err
	}
	roots, err := r.controlPolicy.NodeStorage(v.State)
	if err != nil {
		return false, err
	}
	for _, x := range roots.Roots() {
		if x.Definition.Key != r.Identity.Public {
			continue
		}
		if within(x.Definition.Path, path) || within(path, x.Definition.Path) {
			return true, nil
		}
		// A "<disk>:/path" and an absolute path can name the same place: compare where they are on this node.
		a, ea := nodestorage.ResolveRootPath(x.Definition.Path)
		b, eb := nodestorage.ResolveRootPath(path)
		if ea == nil && eb == nil && (within(a, b) || within(b, a)) {
			return true, nil
		}
	}
	return false, nil
}
