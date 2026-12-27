// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/reconcile"
)

// folderCacheFixture is a folder build with its cache made, not yet closed.
func folderCacheFixture(t *testing.T) *nativeFixture {
	t.Helper()
	return newNativeFixtureWithSpec(t, false, func(spec *JobSpec) {
		spec.Folder = &FolderInput{Digest: [32]byte{1}, Entries: 1, Bytes: 1, Root: spec.Scope.Root, Dockerfile: spec.Scope.Dockerfile, ExpandedLimit: spec.Scope.ExpandedLimit}
		spec.Scope, spec.Seal = UploadScope{}, SealReceipt{}
		spec.Version, spec.Number, spec.ContextRevision = [32]byte{}, 0, 0
		spec.Context.ID, spec.Context.Tags, spec.Commit = "", []string{"1.2"}, ""
	})
}

func closeFolderFixture(t *testing.T, f *nativeFixture) {
	t.Helper()
	nativeCachePruneTestIdle(t, f)
	if err := f.jobs.BeginRootReturn(f.spec, JobRoot); err != nil {
		t.Fatal(err)
	}
	if err := f.jobs.FinishRootReturn(f.spec, JobRoot); err != nil {
		t.Fatal(err)
	}
	_, private := testScope(1, [32]byte{1})
	if _, err := f.jobs.SealCompletion(f.grant, JobResult{Code: "BUILD_FAILED"}, 110, private); err != nil {
		t.Fatal(err)
	}
}

func folderCacheLease(f *nativeFixture) reconcile.Lease {
	return reconcile.Lease{Generation: f.spec.Root().Generation, Token: uint64(CacheRoot)}
}

func TestFolderCacheInUseIsNotRemoved(t *testing.T) {
	f := folderCacheFixture(t)
	root := nativeTestRoot(t, f.spec)
	cachePath := nativeWorkspacePaths(f.spec, f.plan)[2]
	if err := f.jobs.RemoveFolderCache(f.ctx(), f.spec, folderCacheLease(f), int(root.Fd())); !errors.Is(err, ErrUsed) {
		t.Fatal("cache of a build that is not closed", err)
	}
	if err := f.jobs.ForgetFolderBuild(f.spec); !errors.Is(err, ErrUsed) {
		t.Fatal("record of a build that is not closed", err)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatal(err)
	}
}

func TestFolderCacheRemovalDeletesOnlyItsDirectoryAndALaterBuildStartsEmpty(t *testing.T) {
	f := folderCacheFixture(t)
	closeFolderFixture(t, f)
	root := nativeTestRoot(t, f.spec)
	cachePath := nativeWorkspacePaths(f.spec, f.plan)[2]
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cachePath, "link")); err != nil {
		t.Fatal(err)
	}
	if err := f.jobs.RemoveFolderCache(f.ctx(), f.spec, folderCacheLease(f), int(root.Fd())); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(cachePath); !os.IsNotExist(err) {
		t.Fatal("cache kept", err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "preserve" {
		t.Fatal("deletion followed a link out of the cache", err)
	}
	// Interrupted before the borrow was returned: finished from the record.
	f.reopen()
	if state, err := f.jobs.FolderCacheOf(f.spec); err != nil || !state.Exists || !state.Removing {
		t.Fatal("removal forgotten", state, err)
	}
	if _, err := f.jobs.cacheBorrow(f.spec, f.plan, true); !errors.Is(err, ErrUsed) {
		t.Fatal("cache borrowed while it is removed", err)
	}
	if err := f.jobs.RemoveFolderCache(f.ctx(), f.spec, folderCacheLease(f), -1); err != nil {
		t.Fatal(err)
	}
	if err := f.jobs.FinishFolderCacheRemoval(f.spec); err != nil {
		t.Fatal(err)
	}
	if state, err := f.jobs.FolderCacheOf(f.spec); err != nil || state.Exists || state.Removing {
		t.Fatal("cache entry kept", state, err)
	}
	if activity, err := f.jobs.TenantActivity(f.spec.Tenant); err != nil || !activity.Empty() {
		t.Fatal("borrow left counted", activity, err)
	}
	if err := f.jobs.ForgetFolderBuild(f.spec); err != nil {
		t.Fatal(err)
	}
	if records, err := f.jobs.Records(); err != nil || len(records) != 0 {
		t.Fatal("record kept", records, err)
	}
}

func TestFolderCacheRemovalKeepsADirectoryItDidNotMake(t *testing.T) {
	f := folderCacheFixture(t)
	closeFolderFixture(t, f)
	root := nativeTestRoot(t, f.spec)
	cachePath := nativeWorkspacePaths(f.spec, f.plan)[2]
	if err := os.Rename(cachePath, cachePath+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cachePath, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(cachePath, "someone-elses")
	if err := os.WriteFile(other, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.jobs.RemoveFolderCache(f.ctx(), f.spec, folderCacheLease(f), int(root.Fd())); !errors.Is(err, ErrStorage) {
		t.Fatal("another directory at the cache's path", err)
	}
	if data, err := os.ReadFile(other); err != nil || string(data) != "preserve" {
		t.Fatal("deleted", err)
	}
}
