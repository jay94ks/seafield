// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// This node removes what folder builds left on it; the cluster keeps no
// record of them. A cache goes, with the repository's last sent folder, when
// no later build would use it. Of the closed builds of a tenant the newest
// keep their record and log.

const (
	folderCleanupEvery = 5 * time.Minute
	// folderBuildsKept is how many closed folder builds of a tenant keep
	// their record and log, the limit of a tenant's queued context builds.
	folderBuildsKept = 128
)

// folderCacheStale says why the cache spec's build used is to be removed, or
// "". It answers only from what the state does say: a policy or storage root
// that is not found is kept, a deleted or changed one is not. lastUsed is
// when the newest build of the cache was made.
func folderCacheStale(book control.ImageBuildCatalog, roots nodestorage.Catalog, spec imagebuild.JobSpec, lastUsed, now uint64) string {
	ref := spec.Folder.Root
	root, found := roots.Root(ref.Node, ref.ID)
	if found && root.Draining {
		return "its storage root is draining"
	}
	record, found := book.Policy(spec.Tenant)
	if !found {
		return ""
	}
	if record.Deleted {
		return "the tenant's build policy is deleted"
	}
	if !slices.ContainsFunc(record.Spec.Nodes, func(n imagebuild.NodeRoot) bool { return n.Root == ref }) {
		return "the build policy no longer builds in this storage root"
	}
	if record.Spec.BuilderImage != spec.Policy.BuilderImage {
		return "the build policy's builder image changed"
	}
	if days := uint64(record.Spec.Cleanup.UnusedDays); days > 0 && now > lastUsed && now-lastUsed > days*86400 {
		return "unused longer than the build policy keeps caches"
	}
	return ""
}

// forgottenFolderBuilds are the closed folder builds whose record and log go:
// all but the newest folderBuildsKept of each tenant and the newest of every
// cache that still exists, which is how the cache is found again.
func forgottenFolderBuilds(records []imagebuild.NativeRecord, exists func(imagebuild.JobSpec) bool) []imagebuild.JobSpec {
	var closed []imagebuild.JobSpec
	for _, r := range records {
		if r.Spec.Folder != nil && r.Completion != nil {
			closed = append(closed, r.Spec)
		}
	}
	slices.SortFunc(closed, newerBuildFirst)
	kept := map[string]int{}
	seen := map[[32]byte]bool{}
	var out []imagebuild.JobSpec
	for _, spec := range closed {
		cache := imagebuild.CacheIdentity(spec)
		newestOfCache := !seen[cache]
		seen[cache] = true
		kept[spec.Tenant]++
		if kept[spec.Tenant] <= folderBuildsKept || newestOfCache && exists(spec) {
			continue
		}
		out = append(out, spec)
	}
	return out
}

func newerBuildFirst(a, b imagebuild.JobSpec) int {
	switch {
	case a.CreatedAt > b.CreatedAt:
		return -1
	case a.CreatedAt < b.CreatedAt:
		return 1
	}
	return 0
}

// folderCleanupLoop runs cleanFolderBuilds until this server stops, logging a
// failure when it changes.
func (r *Runtime) folderCleanupLoop() {
	tick := time.NewTicker(folderCleanupEvery)
	defer tick.Stop()
	last := ""
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-tick.C:
		}
		said := ""
		if err := r.cleanFolderBuilds(r.ctx); err != nil && r.ctx.Err() == nil {
			said = err.Error()
		}
		if said != "" && said != last {
			slog.Warn("folder build cleanup failed; it is tried again", "error", said)
		} else if said == "" && last != "" {
			slog.Info("folder build cleanup works again")
		}
		last = said
	}
}

// cleanFolderBuilds is one pass over the folder builds of this node. It does
// nothing on a state read without the leader.
func (r *Runtime) cleanFolderBuilds(ctx context.Context) error {
	if r.imageBuild.native == nil || r.nodeRoots == nil {
		return nil
	}
	view, err := r.currentView(ctx)
	return r.cleanFolderBuildsIn(ctx, view, err)
}

// cleanFolderBuildsIn is that pass over view; viewErr is why it was not read.
func (r *Runtime) cleanFolderBuildsIn(ctx context.Context, view cluster.View, err error) error {
	if err != nil || view.Local {
		return errors.Join(errors.New("folder build cleanup: the cluster state is not current"), err)
	}
	native := r.imageBuild.native
	book, err := r.controlPolicy.ImageBuilds(view.State)
	if err != nil {
		return err
	}
	roots, err := r.controlPolicy.NodeStorage(view.State)
	if err != nil {
		return err
	}
	records, err := native.Records()
	if err != nil {
		return err
	}
	newest := map[[32]byte]imagebuild.JobSpec{}
	for _, record := range records {
		if spec := record.Spec; spec.Folder != nil {
			cache := imagebuild.CacheIdentity(spec)
			if old, ok := newest[cache]; !ok || spec.CreatedAt > old.CreatedAt {
				newest[cache] = spec
			}
		}
	}
	now := uint64(time.Now().Unix())
	var failures []error
	for cache, spec := range newest {
		state, err := native.FolderCacheOf(spec)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if !state.Exists {
			continue
		}
		why := folderCacheStale(book, roots, spec, spec.CreatedAt, now)
		if state.Removing {
			why = "a removal was interrupted"
		}
		if why == "" {
			continue
		}
		shared := false
		for other, s := range newest {
			if other != cache && s.Tenant == spec.Tenant && s.Context.Repository == spec.Context.Repository && s.Folder.Root == spec.Folder.Root {
				x, err := native.FolderCacheOf(s)
				shared = shared || err != nil || x.Exists && folderCacheStale(book, roots, s, s.CreatedAt, now) == ""
			}
		}
		if err := r.removeFolderCache(ctx, roots, spec, why, !shared); err != nil {
			failures = append(failures, err)
		}
	}
	exists := func(spec imagebuild.JobSpec) bool {
		state, err := native.FolderCacheOf(spec)
		return err != nil || state.Exists
	}
	for _, spec := range forgottenFolderBuilds(records, exists) {
		err := native.ForgetFolderBuild(spec)
		if errors.Is(err, imagebuild.ErrUsed) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		slog.Info("folder build record and log removed", "tenant", spec.Tenant, "build", spec.ID, "reason", "older than the tenant's newest kept builds")
	}
	return errors.Join(failures...)
}

// removeFolderCache removes one cache and, with dropStore, the repository's
// last sent folder. It holds the repository as a send does, so no folder is
// received and no build queued for it meanwhile; a held one is left for the
// next pass.
func (r *Runtime) removeFolderCache(ctx context.Context, roots nodestorage.Catalog, spec imagebuild.JobSpec, why string, dropStore bool) error {
	busy := spec.Tenant + "\x00" + spec.Context.Repository
	if !r.claimFolderRepository(busy) {
		return nil
	}
	defer r.returnFolderPin(nodestorage.RootPin{}, busy)
	native := r.imageBuild.native
	// Under the claim no build of the repository starts, so this answer holds
	// until the cache is removed.
	if err := native.FolderCacheRemovable(spec); errors.Is(err, imagebuild.ErrUsed) {
		return nil
	} else if err != nil {
		return err
	}
	return removeStoreThenCache(func() error {
		if !dropStore {
			return nil
		}
		return r.removeFolderStore(ctx, roots, spec, why, busy)
	}, func() error {
		return r.removeFolderCacheFiles(ctx, spec, why)
	})
}

// removeFolderStore removes the repository's last sent folder. The caller holds
// the repository.
func (r *Runtime) removeFolderStore(ctx context.Context, roots nodestorage.Catalog, spec imagebuild.JobSpec, why, busy string) error {
	ref := spec.Folder.Root
	root, ok := roots.Root(ref.Node, ref.ID)
	// A draining root takes no new borrow; its files leave with the root.
	if !ok || root.Draining || root.Reference(r.controlPolicy.Cluster) != ref {
		return nil
	}
	store, err := r.retainBuildRoot(ctx, ref, root, folderStoreConsumer(busy))
	if err != nil || store.Directory == nil {
		return errors.Join(imagebuild.ErrStorage, err)
	}
	err = r.imageBuild.folders.RemoveStore(ref.ID, folderStoreBase(store), spec.Tenant, spec.Context.Repository)
	r.returnFolderPin(store, "") // the pin only; the caller frees the repository
	if err != nil {
		return err
	}
	slog.Info("folder build's last sent folder removed", "tenant", spec.Tenant, "repository", spec.Context.Repository, "storage", ref.ID, "reason", why)
	return nil
}

// removeStoreThenCache removes the last sent folder before the cache: the cache
// record is what finds both again, so it goes last.
func removeStoreThenCache(store, cache func() error) error {
	if err := store(); err != nil {
		return err
	}
	return cache()
}

func (r *Runtime) removeFolderCacheFiles(ctx context.Context, spec imagebuild.JobSpec, why string) error {
	native := r.imageBuild.native
	hold, found, err := native.RootHold(spec, imagebuild.CacheRoot)
	if err != nil || !found {
		return err
	}
	consumer, err := native.RootConsumer(spec, imagebuild.CacheRoot)
	if err != nil {
		return err
	}
	pin, pinned, err := r.nodeRoots.RecordedPin(spec.Folder.Root, consumer)
	if err != nil {
		return err
	}
	if !pinned && hold.Lease.Token != 0 && !hold.Returning {
		return imagebuild.ErrStorage
	}
	fd, lease := -1, hold.Lease
	if pinned && !hold.Returning {
		pin, err = r.nodeRoots.OpenRecordedPin(spec.Folder.Root, consumer)
		if err != nil || pin.Directory == nil {
			return errors.Join(imagebuild.ErrStorage, err)
		}
		fd, lease = pin.Directory.FD(), pin.Lease
	}
	err = native.RemoveFolderCache(ctx, spec, lease, fd)
	if pin.Directory != nil {
		err = errors.Join(err, pin.Directory.Close())
		pin.Directory = nil
	}
	if errors.Is(err, imagebuild.ErrUsed) {
		return nil
	}
	if err != nil {
		return err
	}
	if pinned {
		if err := r.nodeRoots.Return(pin); err != nil {
			return err
		}
	}
	if err := native.FinishFolderCacheRemoval(spec); err != nil {
		return err
	}
	slog.Info("folder build cache removed", "tenant", spec.Tenant, "repository", spec.Context.Repository, "storage", spec.Folder.Root.ID, "reason", why)
	return nil
}
