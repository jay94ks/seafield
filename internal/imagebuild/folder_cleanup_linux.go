// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/jay94ks/seafield/internal/reconcile"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"
)

// A folder build is recorded on this node only, so this node removes what it
// left: its cache directory, then its records and logs. Nothing here touches a
// build of a context, whose records the cluster keeps.

// FolderCache is the state of one folder build cache on this node.
type FolderCache struct {
	// Exists is false once the cache was never made or is removed.
	Exists bool
	// Removing: a removal started and must be finished.
	Removing bool
}

// FolderCacheOf reports the cache spec's build used.
func (n *NativeJobs) FolderCacheOf(spec JobSpec) (FolderCache, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	cache, _, err := n.folderCache(spec)
	return FolderCache{Exists: cache.RootHold != nil, Removing: cache.Removing}, err
}

func (n *NativeJobs) folderCache(spec JobSpec) (nativeCacheBorrow, NativePlan, error) {
	var cache nativeCacheBorrow
	if spec.Folder == nil {
		return cache, NativePlan{}, ErrInvalid
	}
	plan, err := PlanNative(spec, n.docker.Owner)
	if err != nil {
		return cache, plan, err
	}
	err = n.db.View(func(tx *bolt.Tx) error {
		cache, err = readNativeCache(tx, spec, plan)
		return err
	})
	return cache, plan, err
}

// cacheInUse: a build that uses cache is not closed.
func (n *NativeJobs) cacheInUse(cache [32]byte) (bool, error) {
	used := false
	err := n.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(nativeBucket).ForEach(func(key, raw []byte) error {
			if len(key) != 64 {
				return nil
			}
			var r NativeRecord
			if json.Unmarshal(raw, &r) != nil {
				return ErrStorage
			}
			if r.Completion == nil && CacheIdentity(r.Spec) == cache {
				used = true
			}
			return nil
		})
	})
	return used, err
}

func (n *NativeJobs) saveFolderCache(plan NativePlan, next nativeCacheBorrow) error {
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > 16<<10 {
		return ErrStorage
	}
	return n.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(nativeBucket).Put(nativeCacheKey(plan.Cache), raw)
	})
}

// FolderCacheRemovable reports ErrUsed while spec's cache cannot be removed: a
// build that is not closed uses it, or it is otherwise held. Nil for a cache
// whose removal already started.
func (n *NativeJobs) FolderCacheRemovable(spec JobSpec) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	_, _, err := n.removableFolderCache(spec)
	return err
}

func (n *NativeJobs) removableFolderCache(spec JobSpec) (nativeCacheBorrow, NativePlan, error) {
	cache, plan, err := n.folderCache(spec)
	if err != nil {
		return cache, plan, err
	}
	if cache.RootHold == nil || cache.Retirement != nil {
		return cache, plan, ErrUsed
	}
	if cache.Removing && cache.RootHold.Returning {
		return cache, plan, nil // the directory is gone; only the borrow is left
	}
	used, err := n.cacheInUse(plan.Cache)
	if err != nil {
		return cache, plan, err
	}
	if used || cache.Owner != ([32]byte{}) {
		return cache, plan, ErrUsed
	}
	return cache, plan, nil
}

// RemoveFolderCache deletes the cache directory of spec's folder build. lease
// and rootFD are the storage root borrow the cache holds; a zero lease means
// none was ever obtained. ErrUsed: the cache cannot be removed now. The files
// are deleted without the jobs' lock; the saved Removing mark refuses every new
// borrow meanwhile. After it succeeds the caller returns the borrow and calls
// FinishFolderCacheRemoval.
func (n *NativeJobs) RemoveFolderCache(ctx context.Context, spec JobSpec, lease reconcile.Lease, rootFD int) error {
	plan, exists, err := n.beginFolderCacheRemoval(ctx, spec, lease, rootFD)
	if err != nil || !exists {
		return err
	}
	name := nativeWorkspaceNames(plan)[2]
	confined, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", rootFD))
	if err != nil {
		return ErrStorage
	}
	err = errors.Join(confined.RemoveAll(name), confined.Close())
	if err != nil {
		return errors.Join(ErrStorage, err)
	}
	if err := syncNativeParent(rootFD, name); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	cache, _, err := n.folderCache(spec)
	if err != nil {
		return err
	}
	if !cache.Removing || cache.Retirement != nil || cache.RootHold == nil || cache.RootHold.Lease != lease {
		return ErrConflict
	}
	return n.saveRemovedFolderCache(plan, cache)
}

func (n *NativeJobs) saveRemovedFolderCache(plan NativePlan, cache nativeCacheBorrow) error {
	returning := *cache.RootHold
	returning.Returning = true
	cache.Directory, cache.RootHold = NativeDirectory{}, &returning
	return n.saveFolderCache(plan, cache)
}

// beginFolderCacheRemoval saves the Removing mark. exists reports that there is
// a directory left to delete.
func (n *NativeJobs) beginFolderCacheRemoval(ctx context.Context, spec JobSpec, lease reconcile.Lease, rootFD int) (NativePlan, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	cache, plan, err := n.removableFolderCache(spec)
	if err != nil {
		return plan, false, err
	}
	if cache.Removing && cache.RootHold.Returning {
		return plan, false, nil
	}
	if cache.RootHold.Returning || cache.RootHold.Returned || cache.RootHold.Lease.Token != 0 && cache.RootHold.Lease != lease {
		return plan, false, ErrStorage
	}
	if lease.Token == 0 {
		if cache.Directory.valid() {
			return plan, false, ErrStorage
		}
		cache.Removing, cache.RootHold = true, &NativeRootHold{Returning: true}
		return plan, false, n.saveFolderCache(plan, cache)
	}
	var pinned unix.Stat_t
	if rootFD < 0 || unix.Fstat(rootFD, &pinned) != nil || pinned.Mode&unix.S_IFMT != unix.S_IFDIR {
		return plan, false, ErrStorage
	}
	name := nativeWorkspaceNames(plan)[2]
	leaf, leafStat, openErr := openNativeDirectory(rootFD, name)
	exists := openErr == nil
	if openErr != nil && !errors.Is(openErr, unix.ENOENT) {
		return plan, false, ErrStorage
	}
	if exists {
		// Only the directory this cache made, or one allocated for it and
		// left empty, is deleted.
		if cache.Directory.valid() && nativeDirectory(leafStat) != cache.Directory {
			_ = leaf.Close()
			return plan, false, ErrStorage
		}
		if !cache.Directory.valid() {
			children, _ := leaf.ReadDir(1)
			if len(children) != 0 || leafStat.Uid != nativeBuilderUID {
				_ = leaf.Close()
				return plan, false, ErrStorage
			}
		}
		if err := leaf.Close(); err != nil {
			return plan, false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return plan, false, err
	}
	// Saved before the unlink, so an interrupted removal is finished and the
	// half-deleted directory is never used again.
	cache.Removing = true
	hold := *cache.RootHold
	hold.Lease = lease
	cache.RootHold = &hold
	if err := n.saveFolderCache(plan, cache); err != nil {
		return plan, false, err
	}
	if !exists {
		return plan, false, n.saveRemovedFolderCache(plan, cache)
	}
	return plan, true, nil
}

// FinishFolderCacheRemoval forgets the cache after its borrow is returned, so
// a later build of the same repository starts an empty one.
func (n *NativeJobs) FinishFolderCacheRemoval(spec JobSpec) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	cache, plan, err := n.folderCache(spec)
	if err != nil {
		return err
	}
	if cache.RootHold == nil {
		return nil
	}
	if !cache.Removing || !cache.RootHold.Returning {
		return ErrConflict
	}
	return n.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(nativeBucket)
		if err := b.Delete(cacheUsageKey(plan.Cache)); err != nil {
			return err
		}
		return b.Delete(nativeCacheKey(plan.Cache))
	})
}

// ForgetFolderBuild deletes the record and the logs of a closed folder build.
// ErrUsed: it is not closed, still holds its job's storage borrow, or is read.
func (n *NativeJobs) ForgetFolderBuild(spec JobSpec) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if spec.Folder == nil {
		return ErrInvalid
	}
	r, err := n.load(spec)
	if err != nil {
		return err
	}
	h := spec.Digest()
	if r.Completion == nil || r.Root != nil && !r.Root.Returned || n.readers[h] != 0 || n.logging[h] || n.logWriters[h] || n.solving[h] {
		return ErrUsed
	}
	return n.db.Update(func(tx *bolt.Tx) error {
		if err := deleteLogs(tx.Bucket(nativeBucket), spec); err != nil {
			return err
		}
		return tx.Bucket(nativeBucket).Delete(nativeKey(spec))
	})
}
