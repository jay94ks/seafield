// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// ErrFolderBusy: the repository's store is receiving another folder, or the
// tenant's room is taken by transfers still running.
var ErrFolderBusy = errors.New("another folder of this repository or tenant is being received")

// FolderStores is the builder node's folder stores under one base directory.
// It admits one transfer per store and keeps the stores of one tenant, taken
// together, within the tenant's limit.
type FolderStores struct {
	mu     sync.Mutex
	active map[string]int64 // store (root and directory under it) → bytes it may hold
}

func NewFolderStores() *FolderStores {
	return &FolderStores{active: map[string]int64{}}
}

// FolderTransfer is one admitted transfer. Close releases the store.
type FolderTransfer struct {
	*FolderReceive
	// Removed is how many of the tenant's idle stores were removed to make
	// room for this transfer.
	Removed int

	stores *FolderStores
	dir    string
	key    string
	once   sync.Once
}

func (t *FolderTransfer) Close() {
	t.once.Do(func() {
		t.FolderReceive.Close()
		_ = t.store.Close()
		t.stores.mu.Lock()
		delete(t.stores.active, t.key)
		t.stores.mu.Unlock()
	})
}

// Discard closes the transfer and removes its store.
func (t *FolderTransfer) Discard() error {
	err := os.RemoveAll(t.dir)
	t.Close()
	if err != nil {
		return ErrStorage
	}
	return nil
}

// RemoveStore removes the idle store of one repository.
func (s *FolderStores) RemoveStore(root, base, tenant, repository string) error {
	dir, err := FolderStoreDir(base, tenant, repository)
	if err != nil {
		return err
	}
	key := storeKey(root, dir)
	s.mu.Lock()
	if _, busy := s.active[key]; busy {
		s.mu.Unlock()
		return ErrFolderBusy
	}
	// The store is held, not the lock, while its files are deleted.
	s.active[key] = 0
	s.mu.Unlock()
	err = os.RemoveAll(dir)
	s.mu.Lock()
	delete(s.active, key)
	s.mu.Unlock()
	if err != nil {
		return ErrStorage
	}
	return nil
}

// storeKey names a store whatever path its root was opened by.
func storeKey(root, dir string) string {
	return root + "\x00" + filepath.Base(filepath.Dir(dir)) + "\x00" + filepath.Base(dir)
}

// Receive admits list into the store of one repository under base, the
// directory of the storage root named root. limit is the largest
// total file size of the folder, tenantLimit the bytes all stores of the
// tenant may hold. To stay within it, idle stores of the tenant are removed,
// the least recently committed first, and then this repository's own last
// folder; a removed content is sent again when needed. ErrTooLarge: the folder
// alone does not fit.
func (s *FolderStores) Receive(root, base, tenant, repository string, list FolderList, limit, tenantLimit int64) (*FolderTransfer, error) {
	if _, err := list.Check(limit); err != nil {
		return nil, err
	}
	dir, err := FolderStoreDir(base, tenant, repository)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := storeKey(root, dir)
	if _, busy := s.active[key]; busy {
		return nil, ErrFolderBusy
	}
	claim, removed, err := s.room(root, dir, list, tenantLimit)
	if err != nil {
		return nil, err
	}
	store, err := OpenFolderStore(dir)
	if err != nil {
		return nil, err
	}
	receive, err := store.Receive(list, limit)
	if err != nil {
		_ = store.Close()
		return nil, err
	}
	s.active[key] = claim
	return &FolderTransfer{FolderReceive: receive, Removed: removed, stores: s, dir: dir, key: key}, nil
}

// contentBytes is the bytes the distinct contents of lists take.
func contentBytes(lists ...FolderList) int64 {
	seen := map[string]bool{}
	var total int64
	for _, list := range lists {
		for _, e := range list {
			if key := hex.EncodeToString(e.Digest[:]); e.Kind == FolderFile && !seen[key] {
				seen[key] = true
				total += e.Size
			}
		}
	}
	return total
}

type idleStore struct {
	dir   string
	bytes int64
	at    time.Time
}

// room makes space for list in the store at dir and returns the bytes that
// store may hold during the transfer. The caller holds s.mu.
func (s *FolderStores) room(root, dir string, list FolderList, tenantLimit int64) (int64, int, error) {
	alone := contentBytes(list)
	if alone > tenantLimit {
		return 0, 0, ErrTooLarge
	}
	entries, err := os.ReadDir(filepath.Dir(dir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, 0, ErrStorage
	}
	var running, held int64
	var idle []idleStore
	for _, entry := range entries {
		other := filepath.Join(filepath.Dir(dir), entry.Name())
		if claim, busy := s.active[storeKey(root, other)]; busy {
			running += claim
			continue
		}
		if other == dir {
			continue
		}
		x, err := measureStore(other)
		if err != nil {
			return 0, 0, err
		}
		idle = append(idle, x)
		held += x.bytes
	}
	if running > tenantLimit-alone {
		return 0, 0, ErrFolderBusy
	}
	// While it receives, the store holds the last folder and the new one.
	var last FolderList
	if store, err := os.Stat(dir); err == nil && store.IsDir() {
		open, err := OpenFolderStore(dir)
		if err != nil {
			return 0, 0, err
		}
		last = open.committed()
		_ = open.Close()
	}
	claim := contentBytes(last, list)
	slices.SortFunc(idle, func(a, b idleStore) int { return a.at.Compare(b.at) })
	removed := 0
	for ; len(idle) > 0 && held > tenantLimit-running-claim; idle = idle[1:] {
		if err := os.RemoveAll(idle[0].dir); err != nil {
			return 0, 0, ErrStorage
		}
		held -= idle[0].bytes
		removed++
	}
	if claim > tenantLimit-running-held {
		if err := os.RemoveAll(dir); err != nil {
			return 0, 0, ErrStorage
		}
		claim = alone
		removed++
	}
	return claim, removed, nil
}

// measureStore is the bytes of the files of an idle store and when it was last
// committed.
func measureStore(dir string) (idleStore, error) {
	out := idleStore{dir: dir}
	if info, err := os.Stat(filepath.Join(dir, "list.json")); err == nil {
		out.at = info.ModTime()
	}
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		out.bytes += info.Size()
		return nil
	})
	if err != nil {
		return idleStore{}, ErrStorage
	}
	return out, nil
}
