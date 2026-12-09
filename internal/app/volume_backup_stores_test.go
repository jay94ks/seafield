// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/storage"
)

// inStore moves the fixture backup into the node-path store at path, signed
// again as the original begin-volume-backup that chose it.
func inStore(t *testing.T, job control.VolumeBackup, path string) control.VolumeBackup {
	t.Helper()
	b := job.Binding
	b.Store = &control.BackupStoreRef{Node: b.Source.Spec.Node, Name: "disk2", Path: path}
	payload, _ := json.Marshal(control.VolumeBackupBegin{Scope: b.Scope, ID: b.ID, MaxBytes: b.MaxBytes, MaxEntries: b.MaxEntries, Compatibility: b.Compatibility, Store: "disk2"})
	b.Origin.Change.Payload = payload
	b.Origin.Signature = ed25519.Sign(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{62}, 32)), control.OperationBytes(b.Origin))
	if b.Origin.VerifyOriginal(b.Scope.Cluster) != nil {
		t.Fatal("store fixture origin")
	}
	job.Binding = b
	return job
}

func TestBackupArtifactsInNodePathStore(t *testing.T) {
	if reranUnprivileged(t) {
		return
	}
	job, f, _ := artifactFixture(t)
	// sfcd keeps its built-in directory at <state>/workload/backups; a store
	// must lie outside <state>.
	path := filepath.Join(t.TempDir(), "state", "workload", "backups")
	store := filepath.Join(t.TempDir(), "disk2", "backups")
	job = inStore(t, job, store)
	m, err := openBackupArtifacts(path, job.Binding.Scope.Cluster, job.Binding.Source.Owner.Key, f)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	c, err := m.Step(context.Background(), job)
	if err != nil || c == nil || f.exports != 1 {
		t.Fatal("store backup", c, err)
	}
	name := backupArtifactName(job.Binding)
	if _, err = os.Stat(filepath.Join(store, name, "archive.tar")); err != nil {
		t.Fatal("archive not in the store", err)
	}
	if _, err = os.Stat(filepath.Join(path, name)); !os.IsNotExist(err) {
		t.Fatal("artifact also in the built-in directory", err)
	}
	if info, err := os.Stat(store); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("store mode", info, err)
	}
	if raw, err := os.ReadFile(filepath.Join(store, "owner.json")); err != nil || len(raw) == 0 {
		t.Fatal("store owner", err)
	}
	// Restart: the store reopens from its owner.json; the backup recovers
	// without a second copy and deletes in the store.
	receipt := c.Receipt
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	if m, err = openBackupArtifacts(path, job.Binding.Scope.Cluster, job.Binding.Source.Owner.Key, f); err != nil {
		t.Fatal(err)
	}
	if c, err = m.Step(context.Background(), job); err != nil || c == nil || c.Receipt != receipt || f.exports != 1 {
		t.Fatal("recover in store", c, err)
	}
	job.Phase, job.Revision, job.Receipt = "Deleting", 3, &receipt
	if c, err = m.Step(context.Background(), job); err != nil || c != nil {
		t.Fatal("delete in store", err)
	}
	if _, err = os.Stat(filepath.Join(store, name, "archive.tar")); !os.IsNotExist(err) {
		t.Fatal("archive retained", err)
	}
}

func TestBackupStoreUnavailableBeforeJournal(t *testing.T) {
	if reranUnprivileged(t) {
		return
	}
	job, f, _ := artifactFixture(t)
	path := filepath.Join(t.TempDir(), "state", "workload", "backups")
	foreign := filepath.Join(t.TempDir(), "foreign")
	if err := os.MkdirAll(foreign, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(foreign, "other"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := openBackupArtifacts(path, job.Binding.Scope.Cluster, job.Binding.Source.Owner.Key, f)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	state := filepath.Dir(filepath.Dir(path))
	for name, where := range map[string]string{"state": filepath.Join(state, "elsewhere"), "foreign": foreign, "root": "/srv/sfc-root/backups"} {
		m.reserved = func(p string) (bool, error) { return p == "/srv/sfc-root/backups", nil }
		j := inStore(t, job, where)
		if _, err = m.Step(context.Background(), j); !errors.Is(err, errBackupStoreUnavailable) {
			t.Fatal(name, "not unavailable", err)
		}
		if _, err = m.journal.Read(backupArtifactKey(j.Binding)); !errors.Is(err, storage.ErrMissing) {
			t.Fatal(name, "refusal left a journal record", err)
		}
	}
	// An unreadable state is not a refusal: the backup waits.
	m.reserved = func(string) (bool, error) { return false, errors.New("no view") }
	if _, err = m.Step(context.Background(), inStore(t, job, filepath.Join(t.TempDir(), "later"))); err == nil || errors.Is(err, errBackupStoreUnavailable) {
		t.Fatal("transient read failed the backup", err)
	}
	if f.exports != 0 {
		t.Fatal("exported", f.exports)
	}
}
