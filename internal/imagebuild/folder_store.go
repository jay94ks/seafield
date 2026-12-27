// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/klauspost/compress/zstd"
)

// FolderStore keeps, on the builder node, the file contents of the last folder
// sent for one repository of one tenant, under its own directory:
//
//	objects/<sha256>  a received and verified content
//	partial/<sha256>  a content received in part
//	list.json         the entries of the last committed folder
//
// A store answers "already held" only from its own directory, and each tenant
// and repository has its own (FolderStoreDir). The caller serves one transfer
// at a time on a store.
type FolderStore struct{ root *os.Root }

// FolderStoreDir is the store directory of one repository of one tenant under
// base.
func FolderStoreDir(base, tenant, repository string) (string, error) {
	if !lifecycle.ValidID(tenant) || repository == "" || len(repository) > 255 {
		return "", ErrInvalid
	}
	name := sha256.Sum256([]byte(repository))
	return filepath.Join(base, tenant, hex.EncodeToString(name[:])), nil
}

// OpenFolderStore opens or creates the store in dir.
func OpenFolderStore(dir string) (*FolderStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, ErrStorage
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrStorage
	}
	for _, sub := range []string{"objects", "partial"} {
		if err := root.Mkdir(sub, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			_ = root.Close()
			return nil, ErrStorage
		}
	}
	return &FolderStore{root: root}, nil
}

func (s *FolderStore) Close() error { return s.root.Close() }

func objectName(digest [32]byte) string  { return "objects/" + hex.EncodeToString(digest[:]) }
func partialName(digest [32]byte) string { return "partial/" + hex.EncodeToString(digest[:]) }

// FolderReceive is one transfer into a store.
type FolderReceive struct {
	store   *FolderStore
	list    FolderList
	needs   []FolderNeed
	left    []FolderNeed
	decoder *zstd.Decoder
	buffer  []byte
}

// Receive starts a transfer of list: it drops what neither the last committed
// folder nor list uses, and works out which contents the store is missing, and
// from where. limit is the largest total file size.
func (s *FolderStore) Receive(list FolderList, limit int64) (*FolderReceive, error) {
	if _, err := list.Check(limit); err != nil {
		return nil, err
	}
	if err := s.prune(s.committed(), list); err != nil {
		return nil, err
	}
	var needs []FolderNeed
	seen := map[[32]byte]bool{}
	for _, e := range list {
		if e.Kind != FolderFile || seen[e.Digest] {
			continue
		}
		seen[e.Digest] = true
		if info, err := s.root.Lstat(objectName(e.Digest)); err == nil && info.Mode().IsRegular() && info.Size() == e.Size {
			continue
		}
		if e.Size == 0 {
			if e.Digest != sha256.Sum256(nil) {
				return nil, ErrDigest
			}
			if err := s.root.WriteFile(objectName(e.Digest), nil, 0o600); err != nil {
				return nil, ErrStorage
			}
			continue
		}
		var offset int64
		if info, err := s.root.Lstat(partialName(e.Digest)); err == nil {
			if info.Mode().IsRegular() && info.Size() < e.Size {
				offset = info.Size()
			} else if err := s.root.Remove(partialName(e.Digest)); err != nil {
				return nil, ErrStorage
			}
		}
		needs = append(needs, FolderNeed{Digest: e.Digest, Offset: offset, Size: e.Size})
	}
	decoder, err := pieceDecoder()
	if err != nil {
		return nil, err
	}
	return &FolderReceive{store: s, list: list, needs: needs, left: append([]FolderNeed(nil), needs...), decoder: decoder, buffer: make([]byte, 0, FolderPieceBytes)}, nil
}

// Needs is what the sender must send, in order.
func (r *FolderReceive) Needs() []FolderNeed { return r.needs }

// List is the folder being received; the caller does not change it.
func (r *FolderReceive) List() FolderList { return r.list }

// Complete reports whether every needed byte arrived.
func (r *FolderReceive) Complete() bool { return len(r.left) == 0 }

func (r *FolderReceive) Close() { r.decoder.Close() }

// Piece stores the next compressed piece and returns once it is written, so
// the caller may acknowledge it. Every piece but the last carries
// FolderPieceBytes of the need stream. Contents are not synced one by one:
// Materialize checks each against its hash again.
func (r *FolderReceive) Piece(compressed []byte) error {
	if len(compressed) == 0 || len(compressed) > maxFolderPieceWire || r.Complete() {
		return ErrInvalid
	}
	data, err := r.decoder.DecodeAll(compressed, r.buffer[:0])
	if err != nil {
		return ErrInvalid
	}
	var want int64
	for _, n := range r.left {
		if want += n.Size - n.Offset; want >= FolderPieceBytes {
			want = FolderPieceBytes
			break
		}
	}
	if int64(len(data)) != want {
		return ErrInvalid
	}
	for len(data) > 0 {
		need := &r.left[0]
		n := int(min(int64(len(data)), need.Size-need.Offset))
		if err := r.append(*need, data[:n]); err != nil {
			return err
		}
		need.Offset += int64(n)
		data = data[n:]
		if need.Offset == need.Size {
			if err := r.store.finish(need.Digest); err != nil {
				return err
			}
			r.left = r.left[1:]
		}
	}
	return nil
}

func (r *FolderReceive) append(need FolderNeed, data []byte) (failure error) {
	file, err := r.store.root.OpenFile(partialName(need.Digest), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return ErrStorage
	}
	defer func() {
		if file.Close() != nil && failure == nil {
			failure = ErrStorage
		}
	}()
	if _, err := file.WriteAt(data, need.Offset); err != nil {
		return ErrStorage
	}
	return nil
}

// finish verifies a fully received content and makes it an object. A content
// that does not hash to its name is dropped, so the next send asks for it
// again from the start.
func (s *FolderStore) finish(digest [32]byte) error {
	file, err := s.root.Open(partialName(digest))
	if err != nil {
		return ErrStorage
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return ErrStorage
	}
	if [32]byte(hash.Sum(nil)) != digest {
		if err := s.root.Remove(partialName(digest)); err != nil {
			return ErrStorage
		}
		return ErrDigest
	}
	if err := s.root.Rename(partialName(digest), objectName(digest)); err != nil {
		return ErrStorage
	}
	return nil
}

// Commit keeps the transfer's list as the last folder and removes every
// content the list does not use.
func (r *FolderReceive) Commit() error {
	if !r.Complete() {
		return ErrConflict
	}
	raw, err := json.Marshal(r.list)
	if err != nil {
		return ErrStorage
	}
	if err := r.store.root.WriteFile("list.new", raw, 0o600); err != nil {
		return ErrStorage
	}
	if err := r.store.root.Rename("list.new", "list.json"); err != nil {
		return ErrStorage
	}
	// Every content of the committed list is complete, so no partial stays.
	return r.store.prune(r.list)
}

// committed is the last committed list; empty when there is none or it cannot
// be read, which only means its contents are asked for again.
func (s *FolderStore) committed() FolderList {
	raw, err := s.root.ReadFile("list.json")
	var list FolderList
	if err != nil || json.Unmarshal(raw, &list) != nil {
		return nil
	}
	return list
}

// prune removes every content none of lists uses, and every partial content
// that is not still to be received for one of them.
func (s *FolderStore) prune(lists ...FolderList) error {
	keep := map[string]bool{}
	for _, list := range lists {
		for _, e := range list {
			if e.Kind == FolderFile {
				keep[path.Base(objectName(e.Digest))] = true
			}
		}
	}
	for _, sub := range []string{"objects", "partial"} {
		entries, err := fs.ReadDir(s.root.FS(), sub)
		if err != nil {
			return ErrStorage
		}
		for _, entry := range entries {
			done := false
			if sub == "partial" {
				_, err := s.root.Lstat("objects/" + entry.Name())
				done = err == nil
			}
			if keep[entry.Name()] && !done {
				continue
			}
			if err := s.root.Remove(sub + "/" + entry.Name()); err != nil {
				return ErrStorage
			}
		}
	}
	return nil
}

// Open reads a content of a completed transfer.
func (r *FolderReceive) Open(digest [32]byte) (io.ReadCloser, error) {
	if !r.Complete() {
		return nil, ErrConflict
	}
	file, err := r.store.root.Open(objectName(digest))
	if err != nil {
		return nil, ErrStorage
	}
	return file, nil
}

// Materialize writes the committed transfer's folder into the empty directory
// dir, for the build to read. Contents are copied, so the build cannot change
// the store, and hashed on the way: a damaged one is removed and reported as
// ErrDigest, so the next send brings it again.
func (r *FolderReceive) Materialize(dir string) error {
	out, err := os.OpenRoot(dir)
	if err != nil {
		return ErrStorage
	}
	defer out.Close()
	// Links are made last, so nothing is written through one.
	for _, e := range r.list {
		switch e.Kind {
		case FolderDirectory:
			if err := out.Mkdir(e.Path, 0o755); err != nil {
				return ErrStorage
			}
		case FolderFile:
			if err := r.store.copyObject(out, e); err != nil {
				return err
			}
		}
	}
	for _, e := range r.list {
		if e.Kind == FolderLink {
			if err := out.Symlink(e.Target, e.Path); err != nil {
				return ErrStorage
			}
		}
	}
	return nil
}

func (s *FolderStore) copyObject(out *os.Root, e FolderEntry) (failure error) {
	in, err := s.root.Open(objectName(e.Digest))
	if err != nil {
		return ErrStorage
	}
	defer in.Close()
	mode := os.FileMode(0o644)
	if e.Executable {
		mode = 0o755
	}
	file, err := out.OpenFile(e.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return ErrStorage
	}
	defer func() {
		if file.Close() != nil && failure == nil {
			failure = ErrStorage
		}
	}()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), in)
	if err != nil {
		return ErrStorage
	}
	if n != e.Size || [32]byte(hash.Sum(nil)) != e.Digest {
		if err := s.root.Remove(objectName(e.Digest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return ErrStorage
		}
		return ErrDigest
	}
	// The process umask must not decide what the build sees.
	if err := file.Chmod(mode); err != nil {
		return ErrStorage
	}
	return nil
}
