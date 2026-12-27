// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/store"
)

func testFiles(t *testing.T) Files {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "seal-key")
	if err := os.WriteFile(key, []byte(strings.Repeat("ab", 32)+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	// a short path: a Unix socket name has little room
	run, err := os.MkdirTemp("", "sfwd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	return Files{DataDir: dir, SealKeyFile: key, ControlSocket: filepath.Join(run, "control.sock")}
}

func restored(t *testing.T, f Files) *store.AutoBackup {
	t.Helper()
	db := f.config().DBPath()
	if ok, err := store.ApplyRestore(db, f.config().RestorePath(), time.Now()); err != nil || !ok {
		t.Fatalf("apply: %v %v", ok, err)
	}
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	row, err := st.GetAutoBackup()
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// A backup taken while the daemon runs, and one taken while it is stopped,
// both bring back the data as it was.
func TestBackupRunningAndStopped(t *testing.T) {
	f := testFiles(t)
	st, err := store.Open(f.config().DBPath())
	if err != nil {
		t.Fatal(err)
	}
	put := func(at string) {
		if err := st.PutAutoBackup(&store.AutoBackup{At: at}); err != nil {
			t.Fatal(err)
		}
	}
	closeControl, err := serveControl(f.ControlSocket, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(f.ControlSocket)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("control socket: %v %v", info, err)
	}
	ctx := context.Background()
	running := filepath.Join(f.DataDir, "running.bak")
	put("01:00")
	if err := CreateBackup(ctx, f, running); err != nil {
		t.Fatal(err)
	}
	put("02:00")
	closeControl()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	stopped := filepath.Join(f.DataDir, "stopped.bak")
	if err := CreateBackup(ctx, f, stopped); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{running: "01:00", stopped: "02:00"} {
		if err := RestoreBackup(f, file); err != nil {
			t.Fatal(err)
		}
		if got := restored(t, f); got == nil || got.At != want {
			t.Fatalf("%s: %+v, want %s", file, got, want)
		}
	}
}

func TestBackupRefusals(t *testing.T) {
	f := testFiles(t)
	st, err := store.Open(f.config().DBPath())
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(f.DataDir, "b")
	// the daemon holds web.db and no control socket answers
	if err := CreateBackup(context.Background(), f, out); err == nil {
		t.Fatal("copied a file another process writes")
	}
	st.Close()
	if err := CreateBackup(context.Background(), f, out); err != nil {
		t.Fatal(err)
	}
	other := f
	other.SealKeyFile = filepath.Join(f.DataDir, "other-key")
	if err := os.WriteFile(other.SealKeyFile, []byte(strings.Repeat("cd", 32)), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := RestoreBackup(other, out); err == nil {
		t.Fatal("opened with another server's key")
	}
	if _, err := os.Stat(f.config().RestorePath()); !os.IsNotExist(err) {
		t.Fatalf("a refused restore left a staged file: %v", err)
	}
	none := f
	none.SealKeyFile = ""
	if err := CreateBackup(context.Background(), none, out); err == nil {
		t.Fatal("wrote an unsealed backup")
	}
}

// root stages a restore into a folder of another user, who swaps the
// temporary file for a link: what it points at keeps its owner.
func TestRestoreDoesNotFollowALink(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing owners needs root")
	}
	f := testFiles(t)
	st, err := store.Open(f.config().DBPath())
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	out := filepath.Join(t.TempDir(), "b")
	if err := CreateBackup(context.Background(), f, out); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "root-only")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(f.DataDir, 12345, 12345); err != nil {
		t.Fatal(err)
	}
	var staged uint32
	checkStaged = func(path string) error {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		staged = info.Sys().(*syscall.Stat_t).Uid
		if err := os.Remove(path); err != nil {
			return err
		}
		return os.Symlink(target, path)
	}
	defer func() { checkStaged = store.Check }()
	if err := RestoreBackup(f, out); err != nil {
		t.Fatal(err)
	}
	if staged != 12345 {
		t.Fatal("the staged file was not given to the folder's owner:", staged)
	}
	info, err := os.Stat(target)
	if err != nil || info.Sys().(*syscall.Stat_t).Uid != 0 {
		t.Fatal("the link's target changed owner", err)
	}
}
