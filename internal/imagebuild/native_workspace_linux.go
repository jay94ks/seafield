// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/nodestorage"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"
)

// These identities remain in the original native job record. No user path,
// auxiliary DB or independently managed Docker volume is introduced.
type NativeDirectory struct {
	Device, Inode  uint64
	UID, GID, Mode uint32
}

func nativeDirectory(st unix.Stat_t) NativeDirectory {
	return NativeDirectory{uint64(st.Dev), st.Ino, st.Uid, st.Gid, st.Mode & 07777}
}
func (d NativeDirectory) valid() bool { return d.Device != 0 && d.Inode != 0 && d.Mode <= 0777 }

type NativeWorkspace struct {
	Root, Job, Input, Output, Cache NativeDirectory
	Ready, Removing, Closed         bool
}

func (w NativeWorkspace) validate() error {
	if !w.Root.valid() {
		return storageFault("the workspace record is inconsistent")
	}
	for _, d := range []NativeDirectory{w.Job, w.Input, w.Output, w.Cache} {
		if d != (NativeDirectory{}) && !d.valid() {
			return storageFault("the workspace record is inconsistent")
		}
	}
	if w.Ready && (!w.Job.valid() || !w.Input.valid() || !w.Output.valid() || !w.Cache.valid()) {
		return storageFault("the workspace record is inconsistent")
	}
	if (w.Input.valid() || w.Output.valid() || w.Cache.valid()) && !w.Job.valid() {
		return storageFault("the workspace record is inconsistent")
	}
	if w.Closed && !w.Removing {
		return storageFault("the workspace record is inconsistent")
	}
	return nil
}

type nativeCacheBorrow struct {
	Schema       uint8
	Root         nodestorage.Reference
	Cache, Owner [32]byte
	Directory    NativeDirectory
	RootHold     *NativeRootHold        `json:",omitempty"`
	Retirement   *NativeCacheRetirement `json:",omitempty"`
	// Removing is set before this node deletes a folder build's cache
	// (RemoveFolderCache); no build borrows the cache while it is set.
	Removing bool `json:",omitempty"`
}

func nativeCacheKey(cache [32]byte) []byte { return []byte("cache/" + hex.EncodeToString(cache[:])) }
func readNativeCache(tx *bolt.Tx, spec JobSpec, p NativePlan) (nativeCacheBorrow, error) {
	b := tx.Bucket(nativeBucket)
	if b == nil {
		return nativeCacheBorrow{}, storageFault("the build cache record is inconsistent")
	}
	c := nativeCacheBorrow{Schema: 1, Root: spec.Root(), Cache: p.Cache}
	raw := b.Get(nativeCacheKey(p.Cache))
	if raw != nil && (len(raw) > 16<<10 || json.Unmarshal(raw, &c) != nil || c.Schema != 1 || c.Root != spec.Root() || c.Cache != p.Cache || c.Directory != (NativeDirectory{}) && !c.Directory.valid()) {
		return nativeCacheBorrow{}, storageFault("the build cache record is inconsistent")
	}
	if c.RootHold != nil && c.RootHold.validate(spec.Root().Generation) != nil {
		return nativeCacheBorrow{}, storageFault("the build cache record is inconsistent")
	}
	if c.RootHold != nil && c.RootHold.Returning && (c.Owner != ([32]byte{}) || c.Directory.valid()) {
		return nativeCacheBorrow{}, storageFault("the build cache record is inconsistent")
	}
	if c.Retirement != nil && (!c.Retirement.valid(c) || c.Retirement.Tenant != spec.Tenant) {
		return nativeCacheBorrow{}, storageFault("the build cache record is inconsistent")
	}
	return c, nil
}
func (n *NativeJobs) cacheBorrow(spec JobSpec, p NativePlan, claim bool) (nativeCacheBorrow, error) {
	var c nativeCacheBorrow
	read := func(tx *bolt.Tx) error {
		b := tx.Bucket(nativeBucket)
		var err error
		c, err = readNativeCache(tx, spec, p)
		if err != nil {
			return err
		}
		if c.Owner != ([32]byte{}) && c.Owner != p.Job {
			return ErrUsed
		}
		if c.Retirement != nil || c.Removing {
			return ErrUsed
		}
		if claim && (c.RootHold == nil || c.RootHold.Lease.Token == 0) {
			return storageFault("the build cache has no storage hold")
		}
		if claim && c.RootHold != nil && (c.RootHold.Returning || c.RootHold.Returned) {
			return ErrUsed
		}
		if claim {
			c.Owner = p.Job
			raw, _ := json.Marshal(c)
			return b.Put(nativeCacheKey(p.Cache), raw)
		}
		if c.Owner != p.Job {
			return storageFault("the build cache is held by another job")
		}
		return nil
	}
	var err error
	if claim {
		err = n.db.Update(read)
	} else {
		err = n.db.View(read)
	}
	return c, err
}
func openNativeDirectory(root int, name string) (*os.File, unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat2(root, name, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV})
	if err != nil {
		return nil, st, err
	}
	f := os.NewFile(uintptr(fd), "imagebuild-owned-directory")
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		_ = f.Close()
		return nil, st, storageFault("a workspace path is not a directory")
	}
	return f, st, nil
}
func openNativeRoot(declared string) (*os.File, unix.Stat_t, error) {
	var st unix.Stat_t
	name, err := nodestorage.ResolveRootPath(declared)
	if err != nil {
		return nil, st, err
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, name, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS})
	if err != nil {
		return nil, st, err
	}
	f := os.NewFile(uintptr(fd), "imagebuild-original-root")
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
		_ = f.Close()
		return nil, st, storageFault("the storage root is not a directory")
	}
	return f, st, nil
}
func syncNativeParent(root int, name string) error {
	f, _, err := openNativeDirectory(root, path.Dir(name))
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
func ensureNativeParent(root int, name string) error {
	if err := unix.Mkdirat(root, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return storageFault("the workspace parent cannot be made: " + err.Error())
	}
	f, st, err := openNativeDirectory(root, name)
	if err != nil {
		return err
	}
	defer f.Close()
	if st.Uid != uint32(os.Geteuid()) || st.Gid != uint32(os.Getegid()) || st.Mode&0777 != 0700 {
		return storageFault("the workspace parent is not sfcd's own private directory")
	}
	if f.Sync() != nil {
		return storageFault("the workspace parent cannot be synced")
	}
	return syncNativeParent(root, name)
}
func prepareNativeDirectory(root int, name string, original NativeDirectory, uid, gid int, mode uint32) (NativeDirectory, error) {
	if original == (NativeDirectory{}) {
		if err := unix.Mkdirat(root, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
			return NativeDirectory{}, storageFault("the workspace directory cannot be made: " + err.Error())
		}
	}
	f, st, err := openNativeDirectory(root, name)
	if err != nil {
		return NativeDirectory{}, err
	}
	defer f.Close()
	if original != (NativeDirectory{}) {
		if nativeDirectory(st) != original || st.Uid != uint32(uid) || st.Gid != uint32(gid) || st.Mode&0777 != mode {
			return NativeDirectory{}, storageFault("the workspace directory changed since it was made")
		}
		return original, nil
	}
	// The original preparation intent exists, but no leaf identity has been
	// committed yet. Only an EMPTY daemon/builder-owned allocation can finish
	// that phase; existing data or a previously recorded inode is never reset.
	if st.Uid != uint32(os.Geteuid()) && st.Uid != uint32(uid) || st.Mode&0777 != 0700 && st.Mode&0777 != mode {
		return NativeDirectory{}, storageFault("the workspace directory is not owned as prepared")
	}
	if entries, err := f.ReadDir(1); len(entries) != 0 || !errors.Is(err, io.EOF) {
		return NativeDirectory{}, storageFault("the workspace directory is not empty")
	}
	if st.Uid != uint32(uid) || st.Gid != uint32(gid) {
		if unix.Fchown(int(f.Fd()), uid, gid) != nil {
			return NativeDirectory{}, storageFault("the workspace owner cannot be set")
		}
	}
	if st.Mode&0777 != mode {
		if unix.Fchmod(int(f.Fd()), mode) != nil {
			return NativeDirectory{}, storageFault("the workspace mode cannot be set")
		}
	}
	if f.Sync() != nil || syncNativeParent(root, name) != nil || unix.Fstat(int(f.Fd()), &st) != nil {
		return NativeDirectory{}, storageFault("the workspace directory cannot be synced")
	}
	if st.Uid != uint32(uid) || st.Gid != uint32(gid) || st.Mode&0777 != mode {
		return NativeDirectory{}, storageFault("the workspace owner or mode did not take")
	}
	return nativeDirectory(st), nil
}

// PrepareWorkspace consumes the actual RootManager-pinned FD, after Accept
// and before shared/native dispatch. Existing leaf/cache data uses only its
// original inode; unknown nonempty paths are neither adopted nor repaired.
func (n *NativeJobs) PrepareWorkspace(ctx context.Context, spec JobSpec, rootFD int) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	r, err := n.load(spec)
	if err != nil {
		return err
	}
	g, err := n.current(ctx, &r, true)
	if err != nil {
		return err
	}
	if !g.Allowed || g.Run.Cancel || g.Run.Terminal() || r.Cancel || r.CreateSent || r.Workspace != nil && (r.Workspace.Removing || r.Workspace.Closed) {
		return ErrConflict
	}
	if r.Root == nil || r.Root.Lease.Token == 0 || r.Root.Returning || r.Root.Returned {
		return storageFault("the job has no storage hold")
	}
	root, st, err := openNativeRoot(spec.Root().Path)
	if err != nil {
		return storageFault("the storage root cannot be opened: " + err.Error())
	}
	defer root.Close()
	var pinned unix.Stat_t
	if rootFD < 0 || unix.Fstat(rootFD, &pinned) != nil || nativeDirectory(pinned) != nativeDirectory(st) {
		return storageFault("the storage root is not the one held")
	}
	// An upload's spool must still be there; a folder job has none.
	if spec.Folder == nil {
		spool, err := OpenExistingSpool(rootFD, spec.Scope.Root, n.db)
		if err != nil {
			return err
		}
		if err = spool.Close(); err != nil {
			return err
		}
	}
	if r.Workspace == nil {
		r.Workspace = &NativeWorkspace{Root: nativeDirectory(st)}
		if err = n.save(r); err != nil {
			return err
		}
	} else if r.Workspace.Root != nativeDirectory(st) {
		return storageFault("the storage root changed since the job began")
	}
	p, err := PlanNative(spec, n.docker.Owner)
	if err != nil {
		return err
	}
	cache, err := n.cacheBorrow(spec, p, true)
	if err != nil {
		return err
	}
	for _, name := range []string{".sfc-imagebuild", ".sfc-imagebuild/jobs", ".sfc-imagebuild/build-cache"} {
		if err := ensureNativeParent(rootFD, name); err != nil {
			return err
		}
	}
	names := nativeWorkspaceNames(p)
	uid, gid := os.Geteuid(), os.Getegid()
	r.Workspace.Job, err = prepareNativeDirectory(rootFD, path.Dir(names[0]), r.Workspace.Job, uid, gid, 0700)
	if err != nil {
		return err
	}
	if err = n.save(r); err != nil {
		return err
	}
	r.Workspace.Input, err = prepareNativeDirectory(rootFD, names[0], r.Workspace.Input, uid, gid, 0755)
	if err != nil {
		return err
	}
	if err = n.save(r); err != nil {
		return err
	}
	r.Workspace.Output, err = prepareNativeDirectory(rootFD, names[1], r.Workspace.Output, nativeBuilderUID, nativeBuilderUID, 0700)
	if err != nil {
		return err
	}
	if err = n.save(r); err != nil {
		return err
	}
	if r.Workspace.Cache != (NativeDirectory{}) && cache.Directory != r.Workspace.Cache {
		return storageFault("the build cache directory changed")
	}
	cache.Directory, err = prepareNativeDirectory(rootFD, names[2], cache.Directory, nativeBuilderUID, nativeBuilderUID, 0700)
	if err != nil {
		return err
	}
	r.Workspace.Cache = cache.Directory
	r.Workspace.Ready = true
	if r.Validate() != nil {
		return storageFault("the workspace record is inconsistent")
	}
	jobRaw, _ := json.Marshal(r)
	cacheRaw, _ := json.Marshal(cache)
	return n.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(nativeBucket)
		if b == nil {
			return storageFault("the native journal has no records")
		}
		var held nativeCacheBorrow
		if json.Unmarshal(b.Get(nativeCacheKey(p.Cache)), &held) != nil || held.Owner != p.Job || held.Root != cache.Root || held.Cache != cache.Cache {
			return storageFault("the build cache hold changed")
		}
		if err := b.Put(nativeCacheKey(p.Cache), cacheRaw); err != nil {
			return err
		}
		return b.Put(nativeKey(spec), jobRaw)
	})
}

type nativeWorkspaceFiles struct {
	root   *os.File
	leaves [3]*os.File
	paths  [3]string
}

func (f *nativeWorkspaceFiles) Close() error {
	var err error
	for _, leaf := range f.leaves {
		if leaf != nil {
			err = errors.Join(err, leaf.Close())
		}
	}
	if f.root != nil {
		err = errors.Join(err, f.root.Close())
	}
	return err
}
func (f *nativeWorkspaceFiles) Sources() []engine.BindSource {
	var out []engine.BindSource
	for i, leaf := range f.leaves {
		if leaf == nil {
			continue
		}
		out = append(out, engine.BindSource{Path: f.paths[i], DirectoryFD: int(leaf.Fd())})
	}
	return out
}
func (n *NativeJobs) openWorkspace(r NativeRecord) (*nativeWorkspaceFiles, error) {
	if r.Workspace == nil || !r.Workspace.Ready || r.Workspace.Removing || r.Workspace.Closed {
		return nil, storageFault("the workspace is not ready")
	}
	if r.Root != nil && (r.Root.Returning || r.Root.Returned) {
		return nil, storageFault("the workspace's storage was returned")
	}
	p, err := PlanNative(r.Spec, n.docker.Owner)
	if err != nil {
		return nil, err
	}
	cache, err := n.cacheBorrow(r.Spec, p, false)
	if err != nil || cache.Directory != r.Workspace.Cache {
		return nil, storageFault("the build cache is not the job's")
	}
	f := &nativeWorkspaceFiles{paths: nativeWorkspacePaths(r.Spec, p)}
	var st unix.Stat_t
	f.root, st, err = openNativeRoot(r.Spec.Root().Path)
	if err != nil || nativeDirectory(st) != r.Workspace.Root {
		_ = f.Close()
		return nil, storageFault("the storage root changed")
	}
	names := nativeWorkspaceNames(p)
	job, st, err := openNativeDirectory(int(f.root.Fd()), filepath.ToSlash(filepath.Dir(names[0])))
	if err != nil || nativeDirectory(st) != r.Workspace.Job {
		if job != nil {
			_ = job.Close()
		}
		_ = f.Close()
		return nil, storageFault("the job directory changed")
	}
	_ = job.Close()
	for i, identity := range []NativeDirectory{r.Workspace.Input, r.Workspace.Output, r.Workspace.Cache} {
		f.leaves[i], st, err = openNativeDirectory(int(f.root.Fd()), names[i])
		if err != nil || nativeDirectory(st) != identity {
			_ = f.Close()
			return nil, storageFault("a workspace directory changed")
		}
	}
	return f, nil
}
