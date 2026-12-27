// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/webd"
)

// webDaemonLeaseSocket is sfcd's socket for sfwd's lease (internal/webd).
func webDaemonLeaseSocket(dir string) string { return filepath.Join(dir, "daemon.sock") }

// webDaemonRetry is how long sfcd waits to open the lease socket again.
const webDaemonRetry = 30 * time.Second

// listenWebDaemon answers sfwd on a server that runs the web as daemon. It
// writes nothing to Raft, and the socket closes with the runtime. The socket
// only feeds a status line, so one that cannot be opened does not stop sfcd:
// it is logged once and tried again until it opens.
func (r *Runtime) listenWebDaemon(dir string) {
	r.webPresenceOn.Do(func() {
		r.webPresence.Logf = func(format string, a ...any) { logsub.Infof(logsub.Web, format, a...) }
		r.webPresence.Writer = r.webWriter
		l, uid, err := r.openWebDaemon(dir)
		if err != nil {
			logsub.Warnf(logsub.Web, "web daemon: the socket for sfwd cannot be opened, trying again: %v", err)
		}
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			retry := r.webDaemonRetry
			if retry == 0 {
				retry = webDaemonRetry
			}
			for l == nil {
				select {
				case <-r.ctx.Done():
					return
				case <-time.After(retry):
				}
				if l, uid, err = r.openWebDaemon(dir); err == nil {
					logsub.Infof(logsub.Web, "web daemon: the socket for sfwd is open")
				}
			}
			if err := webd.Serve(r.ctx, l, uid, &r.webPresence); err != nil {
				logsub.Warnf(logsub.Web, "web daemon: the socket for sfwd stopped: %v", err)
			}
		}()
	})
}

// openWebDaemon opens the lease socket in dir for the daemon's user.
func (r *Runtime) openWebDaemon(dir string) (*net.UnixListener, uint32, error) {
	uid, err := r.clusterApps.daemon.owner()
	if err != nil {
		return nil, 0, err
	}
	if err = prepareHostRunDir(dir); err != nil {
		return nil, 0, err
	}
	l, err := listenOwned(webDaemonLeaseSocket(dir), int(uid))
	return l, uid, err
}

// listenOwned opens a socket for uid alone at path, in a directory only root
// writes; a socket left there is replaced.
func listenOwned(path string, uid int) (*net.UnixListener, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if err == nil {
		return nil, fmt.Errorf("%s is not a socket", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = errors.Join(os.Chmod(path, 0600), os.Lchown(path, uid, -1)); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// webDaemonInReport says in the host report whether this server's sfwd is
// there, once every member reads it.
func (r *Runtime) webDaemonInReport(host *observability.Host) {
	if !r.Engine().ClusterFeatures().Has(buildinfo.MemberWebDaemonV1) {
		if t := host.StartTries; t != nil {
			for i := range t.Rows {
				t.Rows[i].Taken = false
			}
		}
		return
	}
	if r.installation == nil || !r.installation.config.ClusterApps.Web.Daemon() {
		return
	}
	host.WebDaemon = webDaemonReport(r.webPresence.State())
}

func webDaemonReport(s webd.State) *observability.WebDaemon {
	out := &observability.WebDaemon{Up: s.Up, Version: s.Version}
	if !s.Up && !s.Seen.IsZero() {
		out.Seen = uint64(s.Seen.Unix())
	}
	return out
}
