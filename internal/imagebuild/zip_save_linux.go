// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/jay94ks/seafield/internal/nodestorage"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"
)

// nativeZIPSave records one context ZIP the builder node keeps. Scope is set
// once the file is complete and checked.
type nativeZIPSave struct {
	Plan          ZIPSavePlan
	Device, Inode uint64
	Scope         *UploadScope `json:",omitempty"`
}

func (h nativeZIPSave) valid() bool {
	return h.Plan.Validate() == nil && (h.Device == 0) == (h.Inode == 0) && (h.Scope == nil || *h.Scope == h.Plan.ArchiveScope() && h.Inode != 0)
}

// sameZIP reports whether two plans are one send: the same ID, sender and
// context with the same bytes.
func sameZIP(a, b ZIPSavePlan) bool {
	return a.Tenant == b.Tenant && a.ID == b.ID && a.Creator == b.Creator && a.Context == b.Context && a.Length == b.Length && a.Digest == b.Digest
}

func zipSaveKey(tenant, id string) []byte {
	h := digestJSON("sfc-imagebuild-zip-local-id-1", struct{ Tenant, ID string }{tenant, id})
	return []byte("zip-" + hex.EncodeToString(h[:]))
}

func zipSaveName(plan ZIPSavePlan) string {
	h := plan.ArchiveDigest()
	return "zip-" + hex.EncodeToString(h[:]) + ".zip"
}

func readZIPSave(db Transactions, root nodestorage.Reference, tenant, id string) (nativeZIPSave, bool, error) {
	var h nativeZIPSave
	found := false
	err := db.View(func(tx *bolt.Tx) error {
		parent := draftParent(tx, root)
		if parent == nil {
			return nil
		}
		raw := parent.Get(zipSaveKey(tenant, id))
		found = raw != nil
		if found && (len(raw) > 16<<10 || json.Unmarshal(raw, &h) != nil || !h.valid() || h.Plan.Tenant != tenant || h.Plan.ID != id || h.Plan.Root != root) {
			return ErrStorage
		}
		return nil
	})
	return h, found, err
}

func (s *Spool) putZIPSave(h nativeZIPSave) error {
	if !h.valid() {
		return ErrStorage
	}
	raw, _ := json.Marshal(h)
	return s.db.Update(func(tx *bolt.Tx) error {
		parent := draftParent(tx, h.Plan.Root)
		if parent == nil {
			return ErrStorage
		}
		return parent.Put(zipSaveKey(h.Plan.Tenant, h.Plan.ID), raw)
	})
}

// StoredZIPSave reads the plan recorded under an ID on a storage root, and
// whether its file is complete. A repeated send uses the recorded plan.
func StoredZIPSave(db Transactions, root nodestorage.Reference, tenant, id string) (plan ZIPSavePlan, found, kept bool, err error) {
	if db == nil || root.Validate() != nil {
		return plan, false, false, ErrInvalid
	}
	h, found, err := readZIPSave(db, root, tenant, id)
	return h.Plan, found, h.Scope != nil, err
}

// PlanZIP records the intent to keep plan before its bytes arrive, so that an
// abandoned send is found and dropped. ErrConflict: the ID is recorded for
// other bytes.
func (s *Spool) PlanZIP(plan ZIPSavePlan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if plan.Validate() != nil || plan.Root != s.root || s.dir == nil {
		return ErrInvalid
	}
	h, found, err := readZIPSave(s.db, s.root, plan.Tenant, plan.ID)
	switch {
	case err != nil:
		return err
	case found && !sameZIP(h.Plan, plan):
		return ErrConflict
	case found:
		return nil
	}
	return s.putZIPSave(nativeZIPSave{Plan: plan})
}

// PartialZIPSaves are the plans of a context whose file never completed and
// that expired before the given time.
func PartialZIPSaves(db Transactions, root nodestorage.Reference, tenant, context string, before uint64) ([]ZIPSavePlan, error) {
	var out []ZIPSavePlan
	err := eachZIPSave(db, root, func(_ *bolt.Bucket, h nativeZIPSave) error {
		if h.Plan.Tenant == tenant && h.Plan.Context == context && h.Scope == nil && h.Plan.ExpiresAt < before {
			out = append(out, h.Plan)
		}
		return nil
	})
	return out, err
}

// KeptZIPSaves are the plans of a context whose file completed.
func KeptZIPSaves(db Transactions, root nodestorage.Reference, tenant, context string) ([]ZIPSavePlan, error) {
	var out []ZIPSavePlan
	err := eachZIPSave(db, root, func(_ *bolt.Bucket, h nativeZIPSave) error {
		if h.Plan.Tenant == tenant && h.Plan.Context == context && h.Scope != nil {
			out = append(out, h.Plan)
		}
		return nil
	})
	return out, err
}

// DropPartialZIP removes an incomplete save: its file and its record.
func (s *Spool) DropPartialZIP(plan ZIPSavePlan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, found, err := readZIPSave(s.db, s.root, plan.Tenant, plan.ID)
	if err != nil || !found {
		return err
	}
	if h.Plan != plan || h.Scope != nil || s.dir == nil {
		return ErrConflict
	}
	if err := unix.Unlinkat(int(s.dir.Fd()), zipSaveName(plan), 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return ErrStorage
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		parent := draftParent(tx, plan.Root)
		if parent == nil {
			return ErrStorage
		}
		return parent.Delete(zipSaveKey(plan.Tenant, plan.ID))
	})
}

// UnpublishedZIPBytes is the room the tenant's complete ZIP saves on a root
// take that no published version accounts for: waiting to be published or
// collected. An incomplete save holds its bytes in a folder store, which the
// folder stores count. counted says whether the caller accounts for an ID
// elsewhere; skip is left out of the sum.
func UnpublishedZIPBytes(db Transactions, root nodestorage.Reference, tenant, skip string, counted func(id string) bool) (int64, error) {
	var total int64
	err := eachZIPSave(db, root, func(parent *bolt.Bucket, h nativeZIPSave) error {
		if h.Plan.Tenant != tenant || h.Scope == nil || h.Plan.ID == skip || counted(h.Plan.ID) {
			return nil
		}
		// Reclaiming an archive keeps its bucket, marked deleted.
		if bucket := parent.Bucket([]byte(scopeName(*h.Scope))); bucket != nil {
			var header localUpload
			if json.Unmarshal(bucket.Get(spoolHeader), &header) != nil {
				return ErrStorage
			}
			if header.Deleted {
				return nil
			}
		}
		total += h.Plan.Length
		return nil
	})
	return total, err
}

func eachZIPSave(db Transactions, root nodestorage.Reference, visit func(*bolt.Bucket, nativeZIPSave) error) error {
	if db == nil || root.Validate() != nil {
		return ErrInvalid
	}
	return db.View(func(tx *bolt.Tx) error {
		parent := draftParent(tx, root)
		if parent == nil {
			return nil
		}
		cursor := parent.Cursor()
		for key, raw := cursor.Seek([]byte("zip-")); key != nil && bytes.HasPrefix(key, []byte("zip-")); key, raw = cursor.Next() {
			var h nativeZIPSave
			if len(raw) > 16<<10 || json.Unmarshal(raw, &h) != nil || !h.valid() || h.Plan.Root != root {
				return ErrStorage
			}
			if err := visit(parent, h); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveZIP keeps the context ZIP read from src as a sealed archive and returns
// the signed evidence for publishing it. A repeated send uses the recorded
// plan; once its file is complete src is not read and may be nil. The caller has retained the archive's storage root.
func (s *Spool) SaveZIP(ctx context.Context, plan ZIPSavePlan, src io.Reader, key ed25519.PrivateKey) (SavedZIP, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if plan.Validate() != nil || plan.Root != s.root || s.dir == nil || !signingKey(plan.ArchiveScope(), key) {
		return SavedZIP{}, ErrInvalid
	}
	h, found, err := readZIPSave(s.db, s.root, plan.Tenant, plan.ID)
	if err != nil {
		return SavedZIP{}, err
	}
	if found {
		if !sameZIP(h.Plan, plan) {
			return SavedZIP{}, ErrConflict
		}
		plan = h.Plan
	}
	if !found || h.Scope == nil {
		if src == nil {
			return SavedZIP{}, ErrInvalid
		}
		// A file left by an interrupted write is written again.
		if found {
			if err := unix.Unlinkat(int(s.dir.Fd()), zipSaveName(h.Plan), 0); err != nil && !errors.Is(err, unix.ENOENT) {
				return SavedZIP{}, ErrStorage
			}
		}
		if h, err = s.writeZIP(ctx, plan, src); err != nil {
			return SavedZIP{}, err
		}
	}
	scope := *h.Scope
	original := nativeGeneratedArchive{Scope: scope, Plan: h.Plan.ArchiveDigest(), Device: h.Device, Inode: h.Inode}
	fact, err := s.adoptGeneratedArchive(ctx, original, int(s.dir.Fd()), zipSaveName(h.Plan), key, func(ctx context.Context, file *os.File) (Tree, error) {
		return InspectZIP(ctx, file, scope.Length, scope.Dockerfile, scope.ExpandedLimit)
	})
	if err != nil {
		return SavedZIP{}, err
	}
	out := SavedZIP{Schema: 1, Plan: h.Plan, Scope: scope, Fact: fact}
	out.Signature = ed25519.Sign(key, SavedZIPBytes(out))
	return out, nil
}

// writeZIP records the intent, writes the file and records it as complete once
// its length, hash and contents are checked. A refused file is removed.
func (s *Spool) writeZIP(ctx context.Context, plan ZIPSavePlan, src io.Reader) (_ nativeZIPSave, failure error) {
	h := nativeZIPSave{Plan: plan}
	if err := s.putZIPSave(h); err != nil {
		return h, err
	}
	name := zipSaveName(plan)
	fd, err := unix.Openat2(int(s.dir.Fd()), name, &unix.OpenHow{Flags: unix.O_CREAT | unix.O_EXCL | unix.O_RDWR | unix.O_CLOEXEC, Mode: 0600, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV})
	if err != nil {
		return h, ErrStorage
	}
	file := os.NewFile(uintptr(fd), "imagebuild-zip-write")
	defer file.Close()
	defer func() {
		if failure != nil {
			_ = unix.Unlinkat(int(s.dir.Fd()), name, 0)
		}
	}()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || file.Chmod(0600) != nil {
		return h, ErrStorage
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(src, plan.Length+1))
	if err != nil {
		return h, ErrStorage
	}
	if n != plan.Length || !bytes.Equal(hash.Sum(nil), plan.Digest[:]) {
		return h, ErrDigest
	}
	if _, err := InspectZIP(ctx, file, n, plan.Dockerfile, plan.ExpandedLimit); err != nil {
		return h, err
	}
	if file.Sync() != nil || unix.Fsync(int(s.dir.Fd())) != nil {
		return h, ErrStorage
	}
	scope := plan.ArchiveScope()
	h.Device, h.Inode, h.Scope = uint64(st.Dev), st.Ino, &scope
	return h, s.putZIPSave(h)
}
