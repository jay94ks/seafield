// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

var errSpoolReopenUpdate = errors.New("injected spool update failure")

type spoolReopenTransactions struct {
	Transactions
	updates      int
	fail         bool
	beforeUpdate func() error
}

func (d *spoolReopenTransactions) Update(edit func(*bolt.Tx) error) error {
	d.updates++
	if before := d.beforeUpdate; before != nil {
		d.beforeUpdate = nil
		if err := before(); err != nil {
			return err
		}
	}
	if d.fail {
		return errSpoolReopenUpdate
	}
	return d.Transactions.Update(edit)
}

func TestSpoolDurableReopenNeedsNoUpdate(t *testing.T) {
	raw := makeZIP(t, zipInput{name: "Dockerfile", body: "FROM scratch\n"})
	spool, scope, root, db := openTestSpool(t, raw)
	seal, err := adoptTestArchive(spool, scope, raw)
	if err != nil {
		t.Fatal(err)
	}
	writes := &spoolReopenTransactions{Transactions: db, fail: true}
	reopened, err := OpenSpool(int(root.Fd()), scope.Root, writes)
	if err != nil {
		t.Fatal("durable identity required a write", err)
	}
	defer reopened.Close()
	if err := reopened.CheckSeal(scope, seal); err != nil || writes.updates != 0 {
		t.Fatal("durable header/inode required a write", err, writes.updates)
	}
}

func TestSpoolMissingIdentityStillRequiresDurableUpdate(t *testing.T) {
	spool, scope, root, db := openTestSpool(t, []byte("archive"))
	if err := db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(spoolBucket).Bucket(spool.key).Delete([]byte("identity"))
	}); err != nil {
		t.Fatal(err)
	}
	writes := &spoolReopenTransactions{Transactions: db, fail: true}
	if reopened, err := OpenSpool(int(root.Fd()), scope.Root, writes); !errors.Is(err, ErrStorage) || reopened != nil || writes.updates != 1 {
		t.Fatal("missing identity accepted without commit", reopened, err, writes.updates)
	}
	if err := db.View(func(tx *bolt.Tx) error {
		if tx.Bucket(spoolBucket).Bucket(spool.key).Get([]byte("identity")) != nil {
			t.Error("failed commit created identity evidence")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(root.Name(), ".sfc-imagebuild"))
	if err != nil || len(entries) != 0 {
		t.Fatal("failed identity created an artifact", entries, err)
	}
}

func TestSpoolReopenRejectsChangedIdentityAndOriginalInodeWithoutWrites(t *testing.T) {
	t.Run("identity", func(t *testing.T) {
		spool, scope, root, db := openTestSpool(t, []byte("archive"))
		if err := db.Update(func(tx *bolt.Tx) error {
			return tx.Bucket(spoolBucket).Bucket(spool.key).Put([]byte("identity"), []byte("corrupt identity"))
		}); err != nil {
			t.Fatal(err)
		}
		writes := &spoolReopenTransactions{Transactions: db, fail: true}
		if reopened, err := OpenSpool(int(root.Fd()), scope.Root, writes); !errors.Is(err, ErrStorage) || reopened != nil || writes.updates != 0 {
			t.Fatal("corrupt identity rewritten or accepted", err, writes.updates)
		}
	})
	t.Run("directory", func(t *testing.T) {
		_, scope, root, db := openTestSpool(t, []byte("archive"))
		path := filepath.Join(root.Name(), ".sfc-imagebuild")
		if err := os.Rename(path, path+".original"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		writes := &spoolReopenTransactions{Transactions: db, fail: true}
		if reopened, err := OpenSpool(int(root.Fd()), scope.Root, writes); !errors.Is(err, ErrStorage) || reopened != nil || writes.updates != 0 {
			t.Fatal("replacement directory accepted", err, writes.updates)
		}
	})
	t.Run("file", func(t *testing.T) {
		raw := makeZIP(t, zipInput{name: "Dockerfile", body: "FROM scratch\n"})
		spool, scope, root, db := openTestSpool(t, raw)
		seal, err := adoptTestArchive(spool, scope, raw)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root.Name(), ".sfc-imagebuild", scopeName(scope)+".zip")
		if err := os.Rename(path, path+".original"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		writes := &spoolReopenTransactions{Transactions: db, fail: true}
		spool.db = writes
		if err := spool.CheckSeal(scope, seal); !errors.Is(err, ErrStorage) || writes.updates != 0 {
			t.Fatal("replacement inode accepted or evidence rewritten", err, writes.updates)
		}
	})
}

func TestSpoolInitializersRecheckIdentityInUpdate(t *testing.T) {
	t.Run("identity", func(t *testing.T) {
		for _, corrupt := range []bool{false, true} {
			t.Run(map[bool]string{false: "same", true: "changed"}[corrupt], func(t *testing.T) {
				spool, scope, root, db := openTestSpool(t, []byte("archive"))
				var original []byte
				if err := db.Update(func(tx *bolt.Tx) error {
					b := tx.Bucket(spoolBucket).Bucket(spool.key)
					original = bytes.Clone(b.Get([]byte("identity")))
					return b.Delete([]byte("identity"))
				}); err != nil {
					t.Fatal(err)
				}
				concurrent := original
				if corrupt {
					concurrent = []byte("another identity")
				}
				writes := &spoolReopenTransactions{Transactions: db, beforeUpdate: func() error {
					return db.Update(func(tx *bolt.Tx) error {
						return tx.Bucket(spoolBucket).Bucket(spool.key).Put([]byte("identity"), concurrent)
					})
				}}
				reopened, err := OpenSpool(int(root.Fd()), scope.Root, writes)
				if corrupt {
					if !errors.Is(err, ErrStorage) || reopened != nil {
						t.Fatal("concurrent different identity overwritten", err)
					}
				} else {
					if err != nil {
						t.Fatal("same concurrent identity rejected", err)
					}
					defer reopened.Close()
				}
				if err := db.View(func(tx *bolt.Tx) error {
					if !bytes.Equal(tx.Bucket(spoolBucket).Bucket(spool.key).Get([]byte("identity")), concurrent) {
						t.Error("concurrent identity changed")
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			})
		}
	})
}
