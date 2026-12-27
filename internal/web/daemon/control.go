// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/jay94ks/seafield/internal/web/store"
)

// controlBackupPath streams a consistent copy of web.db.
const controlBackupPath = "/backup"

// serveControl listens on a Unix socket only this user and root can open.
func serveControl(path string, st *store.Store, log *slog.Logger) (func(), error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSocket == 0 {
			return nil, errors.New("exists and is not a socket")
		}
		// web.db's lock is ours by now, so no other daemon serves it.
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	// no window in which another user can connect
	old := syscall.Umask(0o177)
	l, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+controlBackupPath, func(w http.ResponseWriter, r *http.Request) {
		if _, err := st.Backup(func(size int64) io.Writer {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
			return w
		}); err != nil {
			log.Error("local backup", "err", err)
		}
	})
	s := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := s.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			log.Error("control socket", "err", err)
		}
	}()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	}, nil
}
