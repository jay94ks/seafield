// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"
)

func openTestSpool(t *testing.T, raw []byte) (*Spool, UploadScope, *os.File, *bolt.DB) {
	t.Helper()
	scope, _ := testScope(int64(len(raw)), sha256.Sum256(raw))
	rootPath := t.TempDir()
	scope.Root.Path = rootPath
	root, err := os.Open(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	db, err := bolt.Open(filepath.Join(t.TempDir(), "observations.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	spool, err := OpenSpool(int(root.Fd()), scope.Root, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = spool.Close() })
	return spool, scope, root, db
}

// adoptTestArchive keeps raw as the sealed archive of scope, the way an
// archive the node wrote itself is taken over.
func adoptTestArchive(spool *Spool, scope UploadScope, raw []byte) (SealReceipt, error) {
	_, key := testScope(1, [32]byte{1})
	source, err := os.MkdirTemp(filepath.Dir(scope.Root.Path), "source-*")
	if err != nil {
		return SealReceipt{}, err
	}
	defer os.RemoveAll(source)
	if err := os.WriteFile(filepath.Join(source, "archive"), raw, 0600); err != nil {
		return SealReceipt{}, err
	}
	dir, err := os.Open(source)
	if err != nil {
		return SealReceipt{}, err
	}
	defer dir.Close()
	var stat unix.Stat_t
	if err := unix.Stat(filepath.Join(source, "archive"), &stat); err != nil {
		return SealReceipt{}, err
	}
	original := nativeGeneratedArchive{Scope: scope, Plan: [32]byte{1}, Device: uint64(stat.Dev), Inode: stat.Ino}
	return spool.adoptGeneratedArchive(context.Background(), original, int(dir.Fd()), "archive", key, func(ctx context.Context, file *os.File) (Tree, error) {
		return InspectZIP(ctx, file, scope.Length, scope.Dockerfile, scope.ExpandedLimit)
	})
}

func TestSpoolKeptArchiveReaderAndReclaimFence(t *testing.T) {
	raw := makeZIP(t, zipInput{name: "Dockerfile", body: "FROM scratch\n"}, zipInput{name: "payload", body: string(bytes.Repeat([]byte{17}, 3*PartBytes))})
	spool, scope, _, _ := openTestSpool(t, raw)
	ctx := context.Background()
	seal, err := adoptTestArchive(spool, scope, raw)
	if err != nil || !seal.Valid(scope) {
		t.Fatal("seal", err)
	}
	reader, err := spool.Open(ctx, scope, seal)
	if err != nil {
		t.Fatal(err)
	}
	if err := spool.Close(); !errors.Is(err, ErrUsed) {
		t.Fatal("open reader lost root pin", err)
	}
	if err := spool.Reclaim(scope, false); !errors.Is(err, ErrUsed) {
		t.Fatal("reclaimed an open reader", err)
	}
	body, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(body, raw) {
		t.Fatal("artifact changed", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := spool.Reclaim(scope, true); !errors.Is(err, ErrUsed) {
		t.Fatal("referenced version reclaimed", err)
	}
	if err := spool.Reclaim(scope, false); err != nil {
		t.Fatal(err)
	}
	if err := spool.Reclaim(scope, false); err != nil {
		t.Fatal("original reclaim recovery", err)
	}
	if _, err := adoptTestArchive(spool, scope, raw); err == nil {
		t.Fatal("tombstone reset into a new archive")
	}
}

func TestSpoolReclaimedBeforeAdoptionLeavesTombstone(t *testing.T) {
	raw := makeZIP(t, zipInput{name: "Dockerfile", body: "FROM scratch\n"})
	spool, scope, _, _ := openTestSpool(t, raw)
	if err := spool.Reclaim(scope, false); err != nil {
		t.Fatal(err)
	}
	evidence, err := spool.ReclaimEvidence(scope)
	if err != nil || evidence == ([32]byte{}) {
		t.Fatal("missing native tombstone", err)
	}
	if _, err := adoptTestArchive(spool, scope, raw); err == nil {
		t.Fatal("reclaimed scope took a new archive")
	}
}

// A header may carry fields this build does not write, lack Complete, or name
// no inode yet. Its file is still reclaimed.
func TestSpoolReclaimsHeadersItDidNotWrite(t *testing.T) {
	for name, attached := range map[string]bool{"attached": true, "creation intent": false} {
		t.Run(name, func(t *testing.T) {
			spool, scope, root, db := openTestSpool(t, []byte("archive"))
			path := filepath.Join(root.Name(), ".sfc-imagebuild", scopeName(scope)+".zip")
			body := []byte{}
			if attached {
				body = []byte("arch")
			}
			if err := os.WriteFile(path, body, 0600); err != nil {
				t.Fatal(err)
			}
			header := map[string]any{"Scope": scope, "Received": 1, "Invalid": false}
			if attached {
				var stat unix.Stat_t
				if err := unix.Stat(path, &stat); err != nil {
					t.Fatal(err)
				}
				header["Device"], header["Inode"] = uint64(stat.Dev), stat.Ino
			}
			raw, err := json.Marshal(header)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Update(func(tx *bolt.Tx) error {
				b, err := tx.Bucket(spoolBucket).Bucket(spool.key).CreateBucket([]byte(scopeName(scope)))
				if err != nil {
					return err
				}
				return b.Put(spoolHeader, raw)
			}); err != nil {
				t.Fatal(err)
			}
			if err := spool.Reclaim(scope, false); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("file left behind", err)
			}
		})
	}
}
