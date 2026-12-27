// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"

	"github.com/jay94ks/seafield/internal/web/seal"
	"github.com/jay94ks/seafield/internal/web/server"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Files names what the local backup commands work on.
type Files struct {
	DataDir       string // directory of web.db
	SealKeyFile   string // this server's web seal key
	ControlSocket string // a running daemon's control socket
}

func (f Files) config() server.Config {
	return server.Config{DataDir: f.DataDir, SealKeyFile: f.SealKeyFile}
}

// box seals and opens backup files without touching the sealed folder.
func (f Files) box() (*seal.Box, error) {
	text, err := f.config().ReadSealKey()
	if err != nil {
		return nil, err
	}
	key, err := seal.ParseKey(text)
	if err != nil {
		return nil, err
	}
	if len(key) == 0 {
		return nil, errors.New("no seal key: a backup is sealed with this server's web seal key (node.yaml cluster_apps.web.seal)")
	}
	return seal.KeyOnly(key)
}

// CreateBackup writes web.db, gzipped and sealed, to out (mode 0600, replaced
// whole). The file is the one the web's scheduled backup writes to a volume.
func CreateBackup(ctx context.Context, f Files, out string) error {
	box, err := f.box()
	if err != nil {
		return err
	}
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	if err := f.copyData(ctx, zw); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	sealed, err := box.SealBlob(server.BackupPurpose, packed.Bytes())
	if err != nil {
		return err
	}
	return writeWhole(out, sealed, nil, nil)
}

// copyData takes a consistent copy of web.db: from the running daemon, or
// from the file itself when no daemon holds it.
func (f Files) copyData(ctx context.Context, w io.Writer) error {
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", f.ControlSocket)
	}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://sfwd"+controlBackupPath, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err == nil {
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("the running daemon answered %s", res.Status)
		}
		_, err = io.Copy(w, res.Body) // a short body is an error
		return err
	}
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("control socket %s: %w", f.ControlSocket, err)
	}
	if err := store.CopyFile(f.config().DBPath(), w); err != nil {
		return fmt.Errorf("%s (a running daemon holds it; its control socket %s does not answer): %w", f.config().DBPath(), f.ControlSocket, err)
	}
	return nil
}

// RestoreBackup checks a backup file and stages it: the daemon swaps it in on
// its next start and keeps the replaced file beside it.
func RestoreBackup(f Files, in string) error {
	box, err := f.box()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	packed, err := box.OpenBlob(server.BackupPurpose, raw)
	if err != nil {
		return err
	}
	zr, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(zr, server.MaxRestore+1))
	if err != nil {
		return err
	}
	if len(data) > server.MaxRestore {
		return fmt.Errorf("the web data in %s is larger than %d bytes", in, server.MaxRestore)
	}
	// The daemon reads the staged file as its own user, also when root
	// stages it.
	dir, err := os.Stat(f.DataDir)
	if err != nil {
		return err
	}
	var owner *syscall.Stat_t
	if st, ok := dir.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		owner = st
	}
	return writeWhole(f.config().RestorePath(), data, owner, checkStaged)
}

// checkStaged is run on the staged file before it takes its name.
var checkStaged = store.Check

// writeWhole puts data at path by a synced temporary file and a rename. The
// file is given to owner (nil: left as made) through its open descriptor:
// its directory may belong to another user, who can put a link in its place.
// ready runs on the temporary file before the rename.
func writeWhole(path string, data []byte, owner *syscall.Stat_t, ready func(string) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil && owner != nil {
		err = tmp.Chown(int(owner.Uid), int(owner.Gid))
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if ready != nil {
		if err := ready(tmp.Name()); err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), path)
}
