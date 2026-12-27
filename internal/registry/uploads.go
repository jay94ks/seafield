// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"slices"
	"time"

	oci "github.com/google/go-containerregistry/pkg/registry"
	"github.com/jay94ks/seafield/internal/registryclient"
)

func (b *Blobs) Begin(ctx context.Context, repo string) (oci.Upload, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.enter(ctx, true) != nil {
		return oci.Upload{}, ErrStorage
	}
	if _, err := repoID(repo); err != nil {
		return oci.Upload{}, err
	}
	if 4*(len(b.uploads)+len(b.blobs)) >= 3*b.limits.Records {
		if err := b.pruneRecords(); err != nil {
			return oci.Upload{}, err
		}
	}
	if len(b.uploads)+len(b.blobs) >= b.limits.Records {
		return oci.Upload{}, b.recordsFull()
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return oci.Upload{}, ErrStorage
	}
	id := hex.EncodeToString(nonce[:])
	if _, exists := b.uploads[id]; exists {
		return oci.Upload{}, ErrStorage
	}
	u := uploadRecord{Schema: 1, Repo: repo, ID: id, Phase: "creating"}
	if err := b.writeUpload(u); err != nil {
		return oci.Upload{}, err
	}
	if err := b.createUpload(u); err != nil {
		b.failed = true
		return oci.Upload{}, err
	}
	u.Phase = "active"
	if err := b.writeUpload(u); err != nil {
		return oci.Upload{}, err
	}
	return uploadView(u), nil
}

func (b *Blobs) createUpload(u uploadRecord) error {
	path := "uploads/" + u.ID
	f, err := b.root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if os.IsExist(err) {
		f, err = b.open(path, os.O_RDWR)
	}
	if err != nil {
		return ErrStorage
	}
	st, err := f.Stat()
	if err != nil || st.Size() != 0 {
		_ = f.Close()
		return ErrStorage
	}
	err = f.Sync()
	closed := f.Close()
	if err != nil || closed != nil || b.syncDir("uploads") != nil {
		return ErrStorage
	}
	return nil
}

func (b *Blobs) Append(ctx context.Context, repo, id string, offset, length int64, body io.Reader) (oci.Upload, error) {
	b.mu.Lock()
	if b.enter(ctx, true) != nil || body == nil || length < -1 {
		b.mu.Unlock()
		return oci.Upload{}, ErrStorage
	}
	u, err := b.lookup(repo, id)
	if err != nil {
		b.mu.Unlock()
		return oci.Upload{}, err
	}
	if u.Phase != "active" || offset != u.Offset || b.busy[id] {
		view := uploadView(u)
		b.mu.Unlock()
		return view, oci.ErrUploadOffset
	}
	remaining := min(b.limits.BlobBytes-u.Offset, b.limits.TotalBytes-b.used-b.inflight)
	if remaining < 0 || length > remaining {
		view := uploadView(u)
		b.mu.Unlock()
		return view, ErrStorage
	}
	f, err := b.open("uploads/"+id, os.O_RDWR)
	if err != nil {
		view := uploadView(u)
		b.mu.Unlock()
		return view, err
	}
	st, err := f.Stat()
	if err == nil && st.Size() == u.Offset {
		_, err = f.Seek(u.Offset, io.SeekStart)
	} else {
		err = ErrStorage
	}
	if err != nil {
		view := uploadView(u)
		b.mu.Unlock()
		_ = f.Close()
		return view, ErrStorage
	}
	b.busy[id] = true
	b.mu.Unlock()

	// The body copy runs without b.mu: other uploads and blob reads proceed.
	// Only this upload is held (busy); quota is taken per write.
	limit := remaining
	if length >= 0 {
		limit = length
	}
	input := contextReader{ctx, body}
	qw := &quotaWriter{b: b, f: f}
	n, copyErr := io.CopyBuffer(qw, io.LimitReader(input, limit), make([]byte, 32<<10))
	if copyErr == nil && n == limit {
		var extra [1]byte
		count, end := input.Read(extra[:])
		if count != 0 || !errors.Is(end, io.EOF) {
			copyErr = ErrStorage
		}
	}
	fail := func(failed bool) (oci.Upload, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if failed {
			b.failed = true
		}
		b.inflight -= n
		delete(b.busy, id)
		return uploadView(u), ErrStorage
	}
	if copyErr != nil || n > limit || length >= 0 && n != length || ctx.Err() != nil {
		bad := f.Truncate(u.Offset) != nil || f.Sync() != nil
		_ = f.Close()
		return fail(bad)
	}
	if n == 0 {
		_ = f.Close()
		b.mu.Lock()
		b.inflight -= n
		delete(b.busy, id)
		b.mu.Unlock()
		return uploadView(u), nil
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return fail(true)
	}
	closeErr := f.Close()
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.busy, id)
	b.inflight -= n
	if closeErr != nil {
		b.failed = true
		return oci.Upload{}, ErrStorage
	}
	// The old offset remains authoritative if this DB write is uncertain.
	u.Offset += n
	if err = b.writeUpload(u); err != nil {
		return oci.Upload{}, err
	}
	b.used += n
	return uploadView(u), nil
}

// quotaWriter reserves quota under b.mu and writes to disk outside it, so a
// slow disk never stalls other requests while the byte quota stays exact.
type quotaWriter struct {
	b *Blobs
	f *os.File
}

func (w *quotaWriter) Write(p []byte) (int, error) {
	w.b.mu.Lock()
	if w.b.failed || w.b.closed || w.b.limits.TotalBytes-w.b.used-w.b.inflight < int64(len(p)) {
		w.b.mu.Unlock()
		return 0, ErrStorage
	}
	w.b.inflight += int64(len(p))
	w.b.mu.Unlock()
	n, err := w.f.Write(p)
	if n < len(p) {
		w.b.mu.Lock()
		w.b.inflight -= int64(len(p) - n)
		w.b.mu.Unlock()
	}
	return n, err
}

func (b *Blobs) Commit(ctx context.Context, repo, id, digest string) (oci.Upload, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.enter(ctx, true) != nil {
		return oci.Upload{}, ErrStorage
	}
	path, err := blobPath(digest)
	if err != nil {
		return oci.Upload{}, err
	}
	u, err := b.lookup(repo, id)
	if err != nil {
		return oci.Upload{}, err
	}
	if u.Phase == "complete" {
		if u.Digest != digest {
			return uploadView(u), oci.ErrDigestMismatch
		}
		return uploadView(u), nil
	}
	if u.Phase != "active" || b.busy[id] {
		return uploadView(u), oci.ErrUploadOffset
	}
	key, _ := blobKey(repo, digest)
	if _, ok := b.blobs[key]; !ok && len(b.uploads)+len(b.blobs) >= b.limits.Records {
		return uploadView(u), b.recordsFull()
	}
	f, err := b.open("uploads/"+id, os.O_RDONLY)
	if err != nil {
		return uploadView(u), err
	}
	b.busy[id] = true
	b.mu.Unlock()
	err = hashFile(ctx, f, u.Offset, digest)
	var hashed os.FileInfo
	if err == nil {
		hashed, _ = f.Stat()
	}
	closed := f.Close()
	b.mu.Lock()
	delete(b.busy, id)
	if b.enter(ctx, true) != nil {
		return oci.Upload{}, ErrStorage
	}
	if err != nil {
		return uploadView(u), err
	}
	if closed != nil || ctx.Err() != nil {
		return uploadView(u), ErrStorage
	}
	u.Phase, u.Digest = "publishing", digest
	if err = b.writeUpload(u); err != nil {
		return oci.Upload{}, err
	}
	// The same publishing intent is resumable even after the rename happened.
	if err = b.publish(ctx, u, path, true); err != nil {
		b.failed = true
		return oci.Upload{}, err
	}
	if err = b.countBytes(); err != nil {
		b.failed = true
		return oci.Upload{}, err
	}
	if hashed != nil && closed == nil {
		// The published file is this very inode: a later pull needs no rehash.
		b.rememberVerified(digest, hashed)
	}
	return uploadView(b.uploads[id]), nil
}

func (b *Blobs) publish(ctx context.Context, u uploadRecord, path string, sourceVerified bool) error {
	if ctx.Err() != nil {
		return ErrStorage
	}
	st, err := b.root.Lstat(path)
	if size, shared := b.sharedSet[u.Digest]; shared {
		// The bytes are already kept in the shared store: the registry keeps
		// no second copy, as when its own file already exists.
		if size != u.Offset || err == nil || !os.IsNotExist(err) {
			return ErrStorage
		}
		if _, e := b.root.Lstat("uploads/" + u.ID); e == nil {
			if e = b.verifyPublicationSource(ctx, u, sourceVerified); e != nil {
				return e
			}
			if b.root.Remove("uploads/"+u.ID) != nil {
				return ErrStorage
			}
		} else if !os.IsNotExist(e) {
			return ErrStorage
		}
	} else if err == nil {
		if !privateFile(st, false) || st.Size() != u.Offset {
			return ErrStorage
		}
		f, e := b.open(path, os.O_RDONLY)
		if e != nil {
			return e
		}
		e = hashFile(ctx, f, u.Offset, u.Digest)
		closed := f.Close()
		if e != nil || closed != nil {
			return ErrStorage
		}
		if _, e = b.root.Lstat("uploads/" + u.ID); e == nil {
			if e = b.verifyPublicationSource(ctx, u, sourceVerified); e != nil {
				return e
			}
			if b.root.Remove("uploads/"+u.ID) != nil {
				return ErrStorage
			}
		} else if !os.IsNotExist(e) {
			return ErrStorage
		}
	} else if os.IsNotExist(err) {
		if e := b.verifyPublicationSource(ctx, u, sourceVerified); e != nil {
			return e
		}
		if b.root.Rename("uploads/"+u.ID, path) != nil {
			return ErrStorage
		}
	} else {
		return ErrStorage
	}
	if b.syncDir("blobs") != nil || b.syncDir("uploads") != nil {
		return ErrStorage
	}
	u.Phase = "complete"
	v := blobRecord{Schema: 1, Repo: u.Repo, Digest: u.Digest, Size: u.Offset, Origin: u.ID, Unpublished: true}
	key, _ := blobKey(v.Repo, v.Digest)
	if old, exists := b.blobs[key]; exists {
		origin, ok := b.uploads[old.Origin]
		if old.Schema != 1 || old.Repo != v.Repo || old.Digest != v.Digest || old.Size != v.Size || !ok || origin.Phase != "complete" || origin.Repo != old.Repo || origin.Digest != old.Digest || origin.Offset != old.Size {
			return ErrStorage
		}
		v = old
		v.Unpublished = true
		v.Retired = false // a new completed upload may precede a new manifest request
	}
	uRaw, _ := json.Marshal(u)
	vRaw, _ := json.Marshal(v)
	if err = b.db.Write(map[string][]byte{uploadPrefix + u.ID: uRaw, key: vRaw}); err != nil {
		b.failed = true
		return ErrStorage
	}
	b.uploads[u.ID], b.blobs[key] = u, v
	return nil
}

func (b *Blobs) verifyPublicationSource(ctx context.Context, u uploadRecord, verified bool) error {
	f, err := b.open("uploads/"+u.ID, os.O_RDONLY)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil && st.Size() != u.Offset {
		err = ErrStorage
	}
	if err == nil && !verified {
		err = hashFile(ctx, f, u.Offset, u.Digest)
	}
	closed := f.Close()
	if err != nil || closed != nil {
		return ErrStorage
	}
	return nil
}

func (b *Blobs) Cancel(ctx context.Context, repo, id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.enter(ctx, true) != nil {
		return ErrStorage
	}
	// An original canceled ID is an idempotent lookup, never a new upload.
	if old, ok := b.uploads[id]; ok && old.Repo == repo && old.Phase == "canceled" {
		return nil
	}
	u, err := b.lookup(repo, id)
	if err != nil {
		return err
	}
	if b.busy[id] {
		return oci.ErrUploadOffset
	}
	if u.Phase != "active" && u.Phase != "creating" {
		return oci.ErrUploadOffset
	}
	return b.cancelLocked(u)
}

// cancelLocked drops an unfinished upload that no request is writing. The
// caller holds b.mu.
func (b *Blobs) cancelLocked(u uploadRecord) error {
	u.Phase = "canceling"
	if err := b.writeUpload(u); err != nil {
		return err
	}
	if err := b.cancelUpload(u); err != nil {
		b.failed = true
		return err
	}
	if err := b.countBytes(); err != nil {
		b.failed = true
		return err
	}
	return nil
}

// uploadAbandonedAfter is how long an unfinished upload may make no progress
// before collection drops it.
const uploadAbandonedAfter = 24 * time.Hour

// cancelAbandonedUploads drops every unfinished upload that no request is
// writing and whose file has not changed for uploadAbandonedAfter. The file's
// modification time is its last progress and survives a restart; a time ahead
// of now is not old, and an upload without its file is left as it is. The
// caller holds b.mu.
func (b *Blobs) cancelAbandonedUploads(ctx context.Context, now time.Time) error {
	for _, id := range slices.Sorted(maps.Keys(b.uploads)) {
		u := b.uploads[id]
		if u.Phase != "active" && u.Phase != "creating" || b.busy[id] {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		st, err := b.root.Lstat("uploads/" + id)
		if err != nil || now.Sub(st.ModTime()) < uploadAbandonedAfter {
			continue
		}
		if err = b.cancelLocked(u); err != nil {
			return err
		}
		log.Printf("registry abandoned upload dropped: repository=%s held=%d last_progress=%s", u.Repo, u.Offset, st.ModTime().UTC().Format(time.RFC3339))
	}
	return nil
}
func (b *Blobs) cancelUpload(u uploadRecord) error {
	path := "uploads/" + u.ID
	st, err := b.root.Lstat(path)
	if err == nil {
		if !privateFile(st, false) || b.root.Remove(path) != nil {
			return ErrStorage
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrStorage
	}
	if b.syncDir("uploads") != nil {
		return ErrStorage
	}
	// The file is gone, so nothing is left to say about this upload.
	return b.forgetUploads(u.ID)
}

func (b *Blobs) forgetUploads(ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	changes := make(map[string][]byte, len(ids))
	for _, id := range ids {
		changes[uploadPrefix+id] = nil
	}
	if err := b.db.Write(changes); err != nil {
		b.failed = true
		return ErrStorage
	}
	for _, id := range ids {
		delete(b.uploads, id)
	}
	return nil
}

// pruneRecords drops the upload records nothing reads any more: canceled
// ones an earlier build kept, and completed ones that are not the origin of
// their blob's record (the same blob uploaded again), which only answer a
// repeated PUT. A blob's origin record stays as long as the blob does. The
// caller holds b.mu.
func (b *Blobs) pruneRecords() error {
	var ids []string
	for id, u := range b.uploads {
		switch u.Phase {
		case "canceled":
			ids = append(ids, id)
		case "complete":
			key, err := blobKey(u.Repo, u.Digest)
			if v, ok := b.blobs[key]; err == nil && ok && v.Origin != id {
				ids = append(ids, id)
			}
		}
	}
	return b.forgetUploads(ids...)
}

// recordsFull is the refusal at the record limit; the registry protocol
// shows its text to the pushing client.
func (b *Blobs) recordsFull() error {
	return fmt.Errorf("%w: the registry holds %d "+registryclient.RecordsFullMessage+", its limit is %d (two per blob, so about %d blobs); delete the tags that are not needed, then run the registry cleaning (sfcli registry gc NAME)", ErrStorage, len(b.uploads)+len(b.blobs), b.limits.Records, b.limits.Records/2)
}
