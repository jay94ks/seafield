// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	"golang.org/x/sys/unix"
)

// SharedBlobs is one server's cluster image store (devel/design/cluster-images.md
// step 2): layer and config blobs that two or more of the server's managed
// registries hold, kept once. Each blob lists the registries that refer to
// it; a registry keeps its own manifests, tags and per-repository records and
// still decides who may read. The store grants no access of its own and is
// never reached over the network.
//
// A blob whose last reference is released stays, with Unreferenced set, for
// the discard step (cluster images step 3) to remove after its grace.
type SharedBlobs struct {
	mu     sync.Mutex
	owner  SharedScope
	path   string
	root   *os.Root
	lock   *storage.Lock
	db     *storage.DB
	limits SharedLimits
	blobs  map[string]sharedBlob
	closed bool
}

// SharedScope is the store's server: only registries of that cluster and
// node may refer to its blobs.
type SharedScope struct {
	Schema        uint8
	Cluster, Node [32]byte
}

func (s SharedScope) valid() bool {
	return s.Schema == 1 && s.Cluster != ([32]byte{}) && s.Node != ([32]byte{})
}

type SharedLimits struct {
	Records int
	// Refs bounds the registries that may refer to one blob.
	Refs int
}

func (l SharedLimits) valid() bool {
	return l.Records > 0 && l.Records <= 1<<18 && l.Refs > 0 && l.Refs <= 4096
}

type sharedBlob struct {
	Schema uint8
	Digest string
	Size   int64
	// Refs are the referring registries' owner keys (SharedOwner), sorted.
	Refs []string `json:",omitempty"`
	// Unreferenced is when the last reference was released (Unix ms).
	Unreferenced uint64 `json:",omitempty"`
	// Discarding: the discard step started removing the file. Opening the
	// store finishes it; nothing refers to the blob any more.
	Discarding bool `json:",omitempty"`
}

const (
	sharedRootKey    = "images/root"
	sharedBlobPrefix = "images/blob/"
)

// SharedOwner is a registry's reference name in a shared store.
func SharedOwner(s Scope) string {
	return cmp.Or(s.Tenant, ClusterOwner) + "/" + s.Registry
}

// ErrOtherStore: the directory holds another cluster's (or server's) image
// store.
var ErrOtherStore = errors.New("the cluster image store there belongs to another cluster or server")

// CheckSharedOwner refuses, with ErrOtherStore, a store directory whose
// database is stamped for another owner. It only reads: that store is never
// opened for writing, changed or removed. A directory without a database
// passes.
func CheckSharedOwner(path string, owner SharedScope) error {
	dbPath := filepath.Join(path, "images.db")
	if _, err := os.Lstat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return ErrStorage
	}
	db, err := storage.OpenReadOnly(dbPath)
	if err != nil {
		return ErrStorage
	}
	defer db.Close()
	stamp, _ := json.Marshal(owner)
	if raw, err := db.GetBounded(sharedRootKey, 4096); err != nil {
		return ErrStorage
	} else if string(raw) != string(stamp) {
		return fmt.Errorf("%w: %w: %s is left as it is; move that directory away once the registries are verified", ErrStorage, ErrOtherStore, path)
	}
	return nil
}

// OpenShared opens (or, in an empty private directory, starts) a server's
// shared store. Like a registry root, files without their DB are known loss.
func OpenShared(ctx context.Context, path string, owner SharedScope, limits SharedLimits) (*SharedBlobs, error) {
	if ctx == nil || ctx.Err() != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path || !owner.valid() || !limits.valid() {
		return nil, ErrStorage
	}
	st, err := os.Lstat(path)
	if err != nil || !privateFile(st, true) {
		return nil, ErrStorage
	}
	if canonical, e := filepath.EvalSymlinks(path); e != nil || canonical != path {
		return nil, ErrStorage
	}
	s := &SharedBlobs{owner: owner, path: path, limits: limits, blobs: map[string]sharedBlob{}}
	ok := false
	defer func() {
		if !ok {
			_ = s.Close()
		}
	}()
	if s.lock, err = storage.LockRoot(path); err != nil {
		return nil, ErrStorage
	}
	if s.root, err = os.OpenRoot(path); err != nil {
		return nil, ErrStorage
	}
	dbPath := filepath.Join(path, "images.db")
	_, e := os.Lstat(dbPath)
	fresh := os.IsNotExist(e)
	if e != nil && !fresh {
		return nil, ErrStorage
	}
	if fresh {
		entries, e := os.ReadDir(path)
		if e != nil {
			return nil, ErrStorage
		}
		for _, entry := range entries {
			if entry.Name() != "node.lock" {
				return nil, ErrStorage
			}
		}
	}
	if !fresh {
		if err = CheckSharedOwner(path, owner); err != nil {
			return nil, err
		}
	}
	if s.db, err = storage.Open(dbPath); err != nil {
		return nil, ErrStorage
	}
	stamp, _ := json.Marshal(owner)
	if fresh {
		if s.root.Mkdir("blobs", 0700) != nil || s.db.Write(map[string][]byte{sharedRootKey: stamp}) != nil {
			return nil, ErrStorage
		}
	} else if raw, e := s.db.GetBounded(sharedRootKey, 4096); e != nil || string(raw) != string(stamp) {
		return nil, ErrStorage
	}
	if err = s.recover(ctx); err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}

func (s *SharedBlobs) recover(ctx context.Context) error {
	rows, err := s.db.ScanBounded(sharedBlobPrefix, s.limits.Records, s.limits.Records*(256+s.limits.Refs*160))
	if err != nil {
		return ErrStorage
	}
	for key, raw := range rows {
		v, e := schema.Decode[sharedBlob](raw)
		if e != nil || !s.validRecord(v) || key != sharedBlobPrefix+v.Digest {
			return ErrStorage
		}
		s.blobs[v.Digest] = v
	}
	for digest, v := range s.blobs {
		if v.Discarding {
			if err := s.finishDiscard(v); err != nil {
				return err
			}
			delete(s.blobs, digest)
		}
	}
	names, err := s.names("blobs")
	if err != nil {
		return err
	}
	for _, name := range names {
		if ctx.Err() != nil {
			return ErrStorage
		}
		if isSharedTemp(name) {
			// An unfinished adoption: its record was never written.
			if s.root.Remove("blobs/"+name) != nil {
				return ErrStorage
			}
			continue
		}
		v, known := s.blobs["sha256:"+name]
		st, e := s.root.Lstat("blobs/" + name)
		if !known || e != nil || !privateFile(st, false) || st.Size() != v.Size {
			return ErrStorage
		}
	}
	for digest, v := range s.blobs {
		path, _ := blobPath(digest)
		if st, e := s.root.Lstat(path); e != nil || !privateFile(st, false) || st.Size() != v.Size {
			return ErrStorage
		}
	}
	return nil
}

func (s *SharedBlobs) validRecord(v sharedBlob) bool {
	if _, err := blobPath(v.Digest); err != nil || v.Schema != 1 || v.Size < 0 || len(v.Refs) > s.limits.Refs || !slices.IsSorted(v.Refs) || len(slices.Compact(slices.Clone(v.Refs))) != len(v.Refs) {
		return false
	}
	return len(v.Refs) == 0 && v.Unreferenced != 0 || len(v.Refs) > 0 && v.Unreferenced == 0 && !v.Discarding
}

func isSharedTemp(name string) bool {
	return len(name) == 64+5 && name[64:] == ".part"
}

func (s *SharedBlobs) names(dir string) ([]string, error) {
	f, err := s.root.Open(dir)
	if err != nil {
		return nil, ErrStorage
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, ErrStorage
	}
	for _, name := range names {
		raw, e := hex.DecodeString(name[:min(len(name), 64)])
		if e != nil || len(raw) != 32 || len(name) != 64 && !isSharedTemp(name) {
			return nil, ErrStorage
		}
	}
	return names, nil
}

func (s *SharedBlobs) enter(ctx context.Context, owner Scope) error {
	if ctx == nil || ctx.Err() != nil || s.closed || !owner.valid() || owner.Cluster != s.owner.Cluster || owner.Node != s.owner.Node {
		return ErrStorage
	}
	return nil
}

func (s *SharedBlobs) write(v sharedBlob) error {
	raw, _ := json.Marshal(v)
	if err := s.db.Write(map[string][]byte{sharedBlobPrefix + v.Digest: raw}); err != nil {
		return ErrStorage
	}
	s.blobs[v.Digest] = v
	return nil
}

// adopt adds owner's reference to digest, first taking the bytes from the
// registry file at src when the store does not have them: a hard link on
// the same file system, otherwise a copy. The stored file is checked against
// its digest before the reference is written. Adopting twice is harmless.
func (s *SharedBlobs) adopt(ctx context.Context, owner Scope, digest string, size int64, src string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(ctx, owner); err != nil {
		return err
	}
	ref := SharedOwner(owner)
	path, err := blobPath(digest)
	if err != nil || size < 0 {
		return ErrStorage
	}
	v, known := s.blobs[digest]
	if known {
		if v.Size != size {
			return ErrStorage
		}
		if _, found := slices.BinarySearch(v.Refs, ref); found {
			return nil
		}
		if len(v.Refs) >= s.limits.Refs {
			return ErrStorage
		}
	} else {
		if len(s.blobs) >= s.limits.Records {
			return ErrStorage
		}
		if err = s.take(ctx, path, digest, size, src); err != nil {
			return err
		}
		v = sharedBlob{Schema: 1, Digest: digest, Size: size}
	}
	v.Refs = append(slices.Clone(v.Refs), ref)
	slices.Sort(v.Refs)
	v.Unreferenced = 0
	return s.write(v)
}

func (s *SharedBlobs) take(ctx context.Context, path, digest string, size int64, src string) error {
	temp := path + ".part"
	_ = s.root.Remove(temp)
	if os.Link(src, filepath.Join(s.path, temp)) != nil {
		if err := s.copyFrom(ctx, temp, src); err != nil {
			_ = s.root.Remove(temp)
			return err
		}
	}
	f, err := s.root.OpenFile(temp, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		_ = s.root.Remove(temp)
		return ErrStorage
	}
	st, err := f.Stat()
	if err == nil && (!privateFile(st, false) || st.Size() != size) {
		err = ErrStorage
	}
	if err == nil {
		err = hashFile(ctx, f, size, digest)
	}
	if closed := f.Close(); err == nil && closed != nil {
		err = ErrStorage
	}
	if err != nil || s.root.Rename(temp, path) != nil || s.syncDir("blobs") != nil {
		_ = s.root.Remove(temp)
		return cmp.Or(err, ErrStorage)
	}
	return nil
}

func (s *SharedBlobs) copyFrom(ctx context.Context, temp, src string) error {
	in, err := os.OpenFile(src, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ErrStorage
	}
	defer in.Close()
	out, err := s.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return ErrStorage
	}
	_, err = io.CopyBuffer(out, contextReader{ctx, in}, make([]byte, 32<<10))
	if err == nil {
		err = out.Sync()
	}
	if closed := out.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return ErrStorage
	}
	return nil
}

func (s *SharedBlobs) syncDir(dir string) error {
	f, err := s.root.Open(dir)
	if err != nil {
		return ErrStorage
	}
	err = f.Sync()
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return ErrStorage
	}
	return nil
}

// release drops owner's reference. Releasing one that is not there is
// harmless, so a registry can repeat it after a crash.
func (s *SharedBlobs) release(ctx context.Context, owner Scope, digest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(ctx, owner); err != nil {
		return err
	}
	v, known := s.blobs[digest]
	if !known {
		return nil
	}
	i, found := slices.BinarySearch(v.Refs, SharedOwner(owner))
	if !found {
		return nil
	}
	v.Refs = slices.Delete(slices.Clone(v.Refs), i, i+1)
	if len(v.Refs) == 0 {
		v.Refs = nil
		v.Unreferenced = uint64(time.Now().UnixMilli())
	}
	return s.write(v)
}

// open returns owner's referenced blob file, checked against its digest.
func (s *SharedBlobs) open(ctx context.Context, owner Scope, digest string, size int64) (*os.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.enter(ctx, owner); err != nil {
		return nil, err
	}
	v, known := s.blobs[digest]
	if _, found := slices.BinarySearch(v.Refs, SharedOwner(owner)); !known || !found || v.Size != size {
		return nil, ErrStorage
	}
	path, _ := blobPath(digest)
	info, err := s.root.Lstat(path)
	if err != nil || !privateFile(info, false) {
		return nil, ErrStorage
	}
	f, err := s.root.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, ErrStorage
	}
	if actual, e := f.Stat(); e != nil || !os.SameFile(info, actual) || actual.Size() != size {
		_ = f.Close()
		return nil, ErrStorage
	}
	return f, nil
}

// SharedBlobView is one shared blob as the server's cluster admin sees it.
type SharedBlobView struct {
	Digest       string
	Size         int64
	Refs         []string `json:",omitempty"`
	Unreferenced uint64   `json:",omitempty"`
}

// Blobs lists the store's blobs by digest.
func (s *SharedBlobs) List() []SharedBlobView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SharedBlobView, 0, len(s.blobs))
	for _, v := range s.blobs {
		out = append(out, SharedBlobView{Digest: v.Digest, Size: v.Size, Refs: slices.Clone(v.Refs), Unreferenced: v.Unreferenced})
	}
	slices.SortFunc(out, func(a, b SharedBlobView) int { return cmp.Compare(a.Digest, b.Digest) })
	return out
}

func (s *SharedBlobs) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var err error
	if s.db != nil {
		err = errors.Join(err, s.db.Close())
	}
	if s.root != nil {
		err = errors.Join(err, s.root.Close())
	}
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
	}
	return err
}

// Bytes is the size of every blob the store keeps, referenced or not: what
// its reservation must cover.
func (s *SharedBlobs) Bytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, v := range s.blobs {
		n += v.Size
	}
	return n
}

// Has reports whether the store keeps digest's bytes.
func (s *SharedBlobs) Has(digest string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.blobs[digest]
	return ok
}

// ReleaseGone drops every reference of a registry that keep does not name:
// registries deleted from the server (cluster images step 2b-2). Their
// markers went with their data, so nothing reads through those references.
// It returns how many references it released.
func (s *SharedBlobs) ReleaseGone(ctx context.Context, keep func(owner string) bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx == nil || ctx.Err() != nil || s.closed {
		return 0, ErrStorage
	}
	digests := make([]string, 0, len(s.blobs))
	for digest := range s.blobs {
		digests = append(digests, digest)
	}
	slices.Sort(digests)
	released := 0
	for _, digest := range digests {
		v := s.blobs[digest]
		refs := slices.DeleteFunc(slices.Clone(v.Refs), func(ref string) bool { return !keep(ref) })
		if len(refs) == len(v.Refs) {
			continue
		}
		released += len(v.Refs) - len(refs)
		v.Refs = refs
		if len(v.Refs) == 0 {
			v.Refs = nil
			v.Unreferenced = uint64(time.Now().UnixMilli())
		}
		if err := s.write(v); err != nil {
			return released, err
		}
	}
	return released, nil
}

// DiscardGrace is how long a blob no registry refers to stays before the
// discard step removes it (Jay 2026-11-28: 7 days). A digest pushed again
// within it only gets its references back.
const DiscardGrace = 7 * 24 * time.Hour

// DiscardResult is what one discard removed.
type DiscardResult struct {
	Blobs int
	Bytes int64
}

// Discard removes the blobs no registry refers to whose last reference was
// released at least grace before now (cluster images step 3). grace 0 is
// the operator's "now" and removes every unreferenced blob; a referenced
// blob is never touched. With digests, only those are considered.
// Each removal writes Discarding, removes the file and then the record, so
// a crash between is finished by the next open.
func (s *SharedBlobs) Discard(ctx context.Context, now time.Time, grace time.Duration, digests []string) (DiscardResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out DiscardResult
	if ctx == nil || ctx.Err() != nil || s.closed || grace < 0 {
		return out, ErrStorage
	}
	if digests == nil {
		for digest := range s.blobs {
			digests = append(digests, digest)
		}
	}
	slices.Sort(digests)
	digests = slices.Compact(digests)
	due := uint64(now.Add(-grace).UnixMilli())
	for _, digest := range digests {
		if ctx.Err() != nil {
			return out, ErrStorage
		}
		v, known := s.blobs[digest]
		if !known || len(v.Refs) != 0 || v.Unreferenced == 0 || v.Unreferenced > due {
			continue
		}
		v.Discarding = true
		if err := s.write(v); err != nil {
			return out, err
		}
		if err := s.finishDiscard(v); err != nil {
			return out, err
		}
		delete(s.blobs, digest)
		out.Blobs++
		out.Bytes += v.Size
	}
	return out, nil
}

// finishDiscard removes a discarding blob's file, if still there, and then
// its record.
func (s *SharedBlobs) finishDiscard(v sharedBlob) error {
	path, err := blobPath(v.Digest)
	if err != nil {
		return ErrStorage
	}
	if err = s.root.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrStorage
	}
	if s.syncDir("blobs") != nil || s.db.Write(map[string][]byte{sharedBlobPrefix + v.Digest: nil}) != nil {
		return ErrStorage
	}
	return nil
}
