// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/storage"
	"golang.org/x/sys/unix"
)

// sharedMarker says a digest's bytes live in the server's shared store, not
// in this registry's objects: its per-repository records stay as they were.
type sharedMarker struct {
	Schema uint8
	Digest string
	Size   int64
}

// MergeCandidates lists the published blobs this registry still keeps
// itself, by digest and size. A blob of an upload still waiting for its
// manifest is left out (cluster-images.md step 2, rule 1).
func (b *Blobs) MergeCandidates(ctx context.Context) (map[string]int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.enter(ctx, true) != nil {
		return nil, ErrStorage
	}
	out := map[string]int64{}
	held := map[string]bool{}
	for _, v := range b.blobs {
		if v.Unpublished {
			held[v.Digest] = true
		}
		if _, shared := b.sharedSet[v.Digest]; !shared {
			out[v.Digest] = v.Size
		}
	}
	for _, u := range b.uploads {
		if u.Phase == "publishing" {
			held[u.Digest] = true
		}
	}
	for digest := range held {
		delete(out, digest)
	}
	return out, nil
}

// SharedDigests lists the digests this registry keeps in the shared store.
func (b *Blobs) SharedDigests(ctx context.Context) (map[string]int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.enter(ctx, false) != nil {
		return nil, ErrStorage
	}
	out := make(map[string]int64, len(b.sharedSet))
	for digest, size := range b.sharedSet {
		out[digest] = size
	}
	return out, nil
}

// Share moves a published blob's bytes into the shared store: the reference
// is written there first, then this registry's marker, then its own copy is
// removed. A crash between leaves either an extra reference (ReconcileShared
// drops it) or an extra copy (opening the store removes it). Readers keep
// whatever file they opened.
func (b *Blobs) Share(ctx context.Context, digest string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.enter(ctx, true) != nil || b.shared == nil {
		return ErrStorage
	}
	path, err := blobPath(digest)
	if err != nil {
		return err
	}
	if _, shared := b.sharedSet[digest]; shared {
		return nil
	}
	size := int64(-1)
	for _, v := range b.blobs {
		if v.Digest != digest {
			continue
		}
		if v.Unpublished || size >= 0 && size != v.Size {
			return ErrStorage
		}
		size = v.Size
	}
	for _, u := range b.uploads {
		if u.Phase == "publishing" && u.Digest == digest {
			return ErrStorage
		}
	}
	if size < 0 {
		return ErrStorage
	}
	if st, e := b.root.Lstat(path); e != nil || !privateFile(st, false) || st.Size() != size {
		return ErrStorage
	}
	if err = b.shared.adopt(ctx, b.scope, digest, size, filepath.Join(b.path, path)); err != nil {
		return err
	}
	raw, _ := json.Marshal(sharedMarker{Schema: 1, Digest: digest, Size: size})
	if err = b.db.Write(map[string][]byte{sharedPrefix + digest: raw}); err != nil {
		b.failed = true
		return ErrStorage
	}
	b.sharedSet[digest] = size
	if b.root.Remove(path) != nil || b.syncDir("blobs") != nil {
		b.failed = true
		return ErrStorage
	}
	return nil
}

// Unshare copies a shared blob back into this registry and drops its
// reference: the "undo all" path, and the fill before this registry's
// Volume leaves the server. The copy is checked before the marker goes.
func (b *Blobs) Unshare(ctx context.Context, digest string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.enter(ctx, false) != nil || b.shared == nil {
		return ErrStorage
	}
	size, shared := b.sharedSet[digest]
	if !shared {
		return nil
	}
	path, err := blobPath(digest)
	if err != nil {
		return err
	}
	if size > b.limits.TotalBytes {
		return ErrStorage
	}
	in, err := b.shared.open(ctx, b.scope, digest, size)
	if err != nil {
		return err
	}
	defer in.Close()
	_ = b.root.Remove(path) // a copy a crash left half-written
	out, err := b.root.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return ErrStorage
	}
	_, err = io.CopyBuffer(out, io.LimitReader(contextReader{ctx, in}, size), make([]byte, 32<<10))
	if err == nil {
		err = out.Sync()
	}
	if err == nil {
		err = hashFile(ctx, out, size, digest)
	}
	if closed := out.Close(); err == nil {
		err = closed
	}
	if err != nil || b.syncDir("blobs") != nil {
		_ = b.root.Remove(path)
		return ErrStorage
	}
	if err = b.db.Write(map[string][]byte{sharedPrefix + digest: nil}); err != nil {
		b.failed = true
		return ErrStorage
	}
	delete(b.sharedSet, digest)
	return b.shared.release(ctx, b.scope, digest)
}

// ReconcileShared drops this registry's shared references that it holds no
// marker for: the leftovers of a crash between the two writes of Share or
// Unshare.
func (b *Blobs) ReconcileShared(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.enter(ctx, false) != nil || b.shared == nil {
		return ErrStorage
	}
	owner := SharedOwner(b.scope)
	for _, v := range b.shared.List() {
		if _, marked := b.sharedSet[v.Digest]; marked {
			continue
		}
		for _, ref := range v.Refs {
			if ref == owner {
				if err := b.shared.release(ctx, b.scope, v.Digest); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// AttachShared gives an open registry the server's shared store, for a
// store that opened after the registry (merging turned on later). It
// refuses another server's store and a second, different store.
func (b *Blobs) AttachShared(s *SharedBlobs) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s == nil || b.enter(context.Background(), false) != nil || s.owner.Cluster != b.scope.Cluster || s.owner.Node != b.scope.Node {
		return ErrStorage
	}
	if b.shared != nil && b.shared != s {
		return ErrStorage
	}
	b.shared = s
	return nil
}

// MergeHolder is one open registry of the server, for PlanMerge.
type MergeHolder struct {
	Key   string
	Blobs *Blobs
}

// MergeItem is one blob to move into the shared store.
type MergeItem struct {
	Digest string
	Size   int64
	// Held: the store already keeps the bytes, so sharing takes no room.
	Held    bool
	Holders []MergeHolder
}

// PlanMerge lists the blobs to share (cluster images step 2b-2): held by
// two or more registries, or by one when the store already keeps the bytes.
// A registry that cannot list its candidates now is left out. Sorted by
// digest.
func PlanMerge(ctx context.Context, holders []MergeHolder, shared *SharedBlobs) []MergeItem {
	byDigest := map[string]*MergeItem{}
	for _, h := range holders {
		candidates, err := h.Blobs.MergeCandidates(ctx)
		if err != nil {
			continue
		}
		for digest, size := range candidates {
			item := byDigest[digest]
			if item == nil {
				item = &MergeItem{Digest: digest, Size: size}
				byDigest[digest] = item
			}
			if item.Size != size {
				continue // one digest with two sizes is broken data: leave it
			}
			item.Holders = append(item.Holders, h)
		}
	}
	var out []MergeItem
	for _, item := range byDigest {
		item.Held = shared.Has(item.Digest)
		if len(item.Holders) >= 2 || item.Held && len(item.Holders) == 1 {
			out = append(out, *item)
		}
	}
	slices.SortFunc(out, func(a, b MergeItem) int { return strings.Compare(a.Digest, b.Digest) })
	return out
}

// UnshareAll fills every shared blob back into this registry's own objects
// (cluster images step 3c): a registry stopping for good, whose Volume may
// next be moved, backed up or archived, must not depend on the server's
// shared store. It stops at the first blob that does not fit and returns how
// many it filled.
func (b *Blobs) UnshareAll(ctx context.Context) (int, error) {
	digests, err := b.SharedDigests(ctx)
	if err != nil {
		return 0, err
	}
	sorted := make([]string, 0, len(digests))
	for digest := range digests {
		sorted = append(sorted, digest)
	}
	slices.Sort(sorted)
	for i, digest := range sorted {
		if err = b.Unshare(ctx, digest); err != nil {
			return i, err
		}
	}
	return len(sorted), nil
}

// ErrSharedMarkers: a registry's data still names blobs in the server's
// shared store, so a copy of it alone would be incomplete.
var ErrSharedMarkers = errors.New("registry data still refers to shared blobs")

// CheckNoSharedMarkers reads a stopped registry's store directory (the
// "registry" directory of its Volume, the one OpenStore takes) without
// writing or leaving it, and fails with ErrSharedMarkers while any shared
// marker is left. It is the cold-export check of registry Volumes (move,
// backup, archive). A store without a database yet has nothing to fill.
func CheckNoSharedMarkers(dir *os.Root) error {
	if dir == nil {
		return ErrStorage
	}
	info, err := dir.Lstat("registry.db")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return ErrStorage
	}
	handle, err := dir.Open(".")
	if err != nil {
		return ErrStorage
	}
	defer handle.Close()
	// The database is opened by name under the directory descriptor opened
	// within the root, read-only.
	db, err := storage.OpenReadOnly(fmt.Sprintf("/proc/self/fd/%d/registry.db", handle.Fd()))
	if err != nil {
		return ErrStorage
	}
	defer db.Close()
	sizes, err := db.SizesBounded(sharedPrefix, 1, 1024)
	if err != nil || len(sizes) != 0 {
		// More than one marker overflows the bound: still markers.
		return ErrSharedMarkers
	}
	return nil
}
