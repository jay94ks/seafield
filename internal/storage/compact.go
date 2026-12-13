// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"
)

// A bbolt file never shrinks: pages freed by a large rewrite (a snapshot
// restore writes every row in one transaction) stay in the file as free pages.
// Compaction copies the live data into a new file and swaps it in.
const (
	// CompactMinFileBytes is the smallest file that auto-compaction looks at.
	CompactMinFileBytes int64 = 256 << 20
	// CompactMinFreeFraction is the share of free pages above which
	// auto-compaction runs.
	CompactMinFreeFraction = 0.5
	// CompactSpaceMargin is the free space that must remain on top of the
	// live data size for the copy to be started.
	CompactSpaceMargin int64 = 64 << 20
	compactTxBytes     int64 = 16 << 20
)

// CompactResult describes one compaction (or the decision not to run one).
type CompactResult struct {
	Before, After int64
	Free          int64 // free bytes inside Before
	Keys          int
	Took          time.Duration
	Skipped       string // why nothing was done, empty when compacted
}

// compactCrash is a test hook: it is called with a step name and may return an
// error to stop the compaction at that step (the "crash").
var compactCrash func(step string) error

func compactStep(step string) error {
	if compactCrash != nil {
		return compactCrash(step)
	}
	return nil
}

// fileFree reports the size of the bbolt file and the free bytes inside it.
func fileFree(path string) (size, free int64, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, err
	}
	b, err := bolt.Open(path, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return 0, 0, err
	}
	defer b.Close()
	s := b.Stats()
	return info.Size(), int64(s.FreePageN+s.PendingPageN) * int64(b.Info().PageSize), nil
}

// CompactIfNeeded compacts path when it is over CompactMinFileBytes and over
// CompactMinFreeFraction free, and the filesystem has room. The caller must
// own the state root (LockRoot) and must not have the database open.
func CompactIfNeeded(path string) (CompactResult, error) {
	size, free, err := fileFree(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return CompactResult{Skipped: "no database"}, nil
		}
		return CompactResult{}, err
	}
	r := CompactResult{Before: size, Free: free}
	if size < CompactMinFileBytes || float64(free) < CompactMinFreeFraction*float64(size) {
		r.Skipped = "not needed"
		return r, nil
	}
	if r.Skipped = spaceShort(path, size-free); r.Skipped != "" {
		return r, nil
	}
	return Compact(path)
}

func spaceShort(path string, live int64) string {
	var st unix.Statfs_t
	if err := unix.Statfs(filepath.Dir(path), &st); err != nil {
		return "cannot read free disk space: " + err.Error()
	}
	avail := int64(st.Bavail) * int64(st.Bsize)
	if avail < live+CompactSpaceMargin {
		return fmt.Sprintf("not enough disk space: %d bytes free, need %d", avail, live+CompactSpaceMargin)
	}
	return ""
}

// Compact copies path into path+".compact", verifies the copy, and renames it
// over path. On any failure the original is untouched. No backup is kept.
func Compact(path string) (r CompactResult, err error) {
	start := time.Now()
	tmp := path + ".compact"
	_ = os.Remove(tmp)
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	size, free, err := fileFree(path)
	if err != nil {
		return r, err
	}
	r = CompactResult{Before: size, Free: free}
	if msg := spaceShort(path, size-free); msg != "" {
		return r, errors.New(msg)
	}
	src, err := bolt.Open(path, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return r, err
	}
	dst, err := bolt.Open(tmp, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		_ = src.Close()
		return r, err
	}
	err = bolt.Compact(dst, src, compactTxBytes)
	if err == nil {
		err = compactStep("copied")
	}
	if err == nil {
		err = dst.Sync()
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = src.Close()
		return r, err
	}
	if err = compactStep("synced"); err != nil {
		_ = src.Close()
		return r, err
	}
	keys, err := verifyCopy(src, tmp)
	_ = src.Close()
	if err != nil {
		return r, fmt.Errorf("compacted copy does not match: %w", err)
	}
	if err = compactStep("verified"); err != nil {
		return r, err
	}
	if err = os.Rename(tmp, path); err != nil {
		return r, err
	}
	if d, derr := os.Open(filepath.Dir(path)); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	info, err := os.Stat(path)
	if err != nil {
		return r, err
	}
	r.After, r.Keys, r.Took = info.Size(), keys, time.Since(start)
	return r, nil
}

// verifyCopy opens the copy and compares every bucket path, key and value with
// the source (this includes the "fsm" record with the applied index).
func verifyCopy(src *bolt.DB, copyPath string) (int, error) {
	dst, err := bolt.Open(copyPath, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return 0, err
	}
	defer dst.Close()
	keys := 0
	err = src.View(func(st *bolt.Tx) error {
		return dst.View(func(dt *bolt.Tx) error {
			n, err := compareTx(st, dt)
			keys = n
			return err
		})
	})
	return keys, err
}

func compareTx(st, dt *bolt.Tx) (int, error) {
	var sn, dn int
	count := func(tx *bolt.Tx, n *int) {
		_ = tx.ForEach(func(_ []byte, b *bolt.Bucket) error { *n++; return nil })
	}
	count(st, &sn)
	count(dt, &dn)
	if sn != dn {
		return 0, fmt.Errorf("bucket count %d != %d", sn, dn)
	}
	total := 0
	err := st.ForEach(func(name []byte, sb *bolt.Bucket) error {
		db := dt.Bucket(name)
		if db == nil {
			return fmt.Errorf("bucket %q missing", name)
		}
		n, err := compareBucket(sb, db, string(name))
		total += n
		return err
	})
	return total, err
}

func compareBucket(sb, db *bolt.Bucket, path string) (int, error) {
	total := 0
	sc, dc := sb.Cursor(), db.Cursor()
	sk, sv := sc.First()
	dk, dv := dc.First()
	for sk != nil || dk != nil {
		if !bytes.Equal(sk, dk) {
			return total, fmt.Errorf("%s: key %q != %q", path, sk, dk)
		}
		if sv == nil { // nested bucket
			cs, cd := sb.Bucket(sk), db.Bucket(dk)
			if cs == nil || cd == nil {
				return total, fmt.Errorf("%s: bucket %q missing", path, sk)
			}
			n, err := compareBucket(cs, cd, path+"/"+string(sk))
			total += n
			if err != nil {
				return total, err
			}
		} else if !bytes.Equal(sv, dv) {
			return total, fmt.Errorf("%s: value of %q differs", path, sk)
		}
		total++
		sk, sv = sc.Next()
		dk, dv = dc.Next()
	}
	return total, nil
}
