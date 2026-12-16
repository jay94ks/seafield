// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/storage"
)

// errBackupStoreUnavailable: this node cannot use a backup's node-path store
// (devel/design/backup-stores.md). Before any copy is recorded the backup
// fails with backup-store-unavailable.
var errBackupStoreUnavailable = errors.New("backup store unavailable")

// backupStoreRoot is one opened node-path store: its own lock and owner.json,
// like the built-in backup directory, without a journal (the built-in
// journal records every backup).
type backupStoreRoot struct {
	root *os.Root
	lock *storage.Lock
	real string // where the store was opened on this node
}

// base is the directory b's artifact lives in: the built-in backup
// directory, or the binding's node-path store, opened once.
func (m *backupArtifacts) base(b control.VolumeBackupBinding) (*os.Root, error) {
	if b.Store == nil {
		return m.root, nil
	}
	if s, ok := m.stores[b.Store.Path]; ok {
		if !nodestorage.DiskPath(b.Store.Path) {
			return s.root, nil
		}
		// A "<disk>:/path" store follows its disk: reopen it when the disk is mounted elsewhere or gone.
		real, err := nodestorage.ResolveRootPath(b.Store.Path)
		if err == nil && real == s.real {
			return s.root, nil
		}
		_ = s.close()
		delete(m.stores, b.Store.Path)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", errBackupStoreUnavailable, b.Store.Path, err)
		}
	}
	if m.reserved != nil {
		reserved, err := m.reserved(b.Store.Path)
		if err != nil {
			return nil, err
		}
		if reserved {
			return nil, fmt.Errorf("%w: %s overlaps a storage root", errBackupStoreUnavailable, b.Store.Path)
		}
	}
	real, err := nodestorage.ResolveRootPath(b.Store.Path)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", errBackupStoreUnavailable, b.Store.Path, err)
	}
	s, err := m.openStore(real)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", errBackupStoreUnavailable, b.Store.Path, err)
	}
	s.real = real
	m.stores[b.Store.Path] = s
	return s.root, nil
}

// openStore makes (0700) and checks a node-path store directory. It refuses
// a path in or over sfcd's state directory or a storage root of this node.
func (m *backupArtifacts) openStore(path string) (*backupStoreRoot, error) {
	if !control.ValidBackupStorePath(path) || within(m.stateDir, path) || within(path, m.stateDir) {
		return nil, errBackupArtifact
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	canonical, e := filepath.EvalSymlinks(path)
	if err != nil || e != nil || canonical != path || !backupPrivate(info, true) {
		return nil, errBackupArtifact
	}
	s := &backupStoreRoot{}
	if s.lock, err = storage.LockRoot(path); err != nil {
		return nil, err
	}
	if s.root, err = os.OpenRoot(path); err == nil {
		err = m.adoptOwner(s.root)
	}
	if err != nil {
		return nil, errors.Join(err, s.close())
	}
	return s, nil
}

// storeUsable reports whether b's store can be used, opening it if needed.
// The built-in directory always can.
func (m *backupArtifacts) storeUsable(b control.VolumeBackupBinding) error {
	_, err := m.base(b)
	return err
}

func (s *backupStoreRoot) close() error {
	var err error
	if s.root != nil {
		err = s.root.Close()
	}
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
	}
	return err
}

func (m *backupArtifacts) closeStores() error {
	var err error
	for p, s := range m.stores {
		err = errors.Join(err, s.close())
		delete(m.stores, p)
	}
	return err
}

func within(parent, child string) bool {
	return child == parent || len(child) > len(parent) && child[:len(parent)] == parent && child[len(parent)] == '/'
}
