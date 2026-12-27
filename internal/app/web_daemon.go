// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/jay94ks/seafield/internal/clusterapp"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/logsub"
)

// The web runs either as its container or as the sfwd host daemon
// (node.yaml cluster_apps.web.run). Each side keeps its own web data; the
// file <state_dir>/cluster-apps/web/side names the side whose data is
// current. A switch stops that side, copies its data to the other, writes the
// marker and only then starts the other side. web.db's own lock refuses the
// copy while the stopped side still has it open.
const (
	webSideContainer = config.WebRunContainer
	webSideDaemon    = config.WebRunDaemon

	webDaemonUnit = "sfwd.service"
	webDaemonUser = "sfwd"

	webDaemonPort       = 47380
	webDaemonDirectPort = 47381

	// webDataKept is how many replaced copies of each kind a side keeps.
	webDataKept  = 2
	webAsideMark = ".before-switch-"
)

// webDaemon is how sfcd reaches the host daemon. The zero value is the real
// host; tests replace the fields.
type webDaemon struct {
	dataDir, runDir string
	uid             func() (uint32, error)
	systemctl       func(ctx context.Context, verb string) error
	// started is set once this sfcd has (re)started the unit.
	started bool
}

func (d *webDaemon) data() string {
	if d.dataDir != "" {
		return d.dataDir
	}
	return "/var/lib/sfwd"
}

func (d *webDaemon) run() string {
	if d.runDir != "" {
		return d.runDir
	}
	return "/run/sfc/web"
}

func (d *webDaemon) env() string     { return filepath.Join(d.run(), "sfwd.env") }
func (d *webDaemon) sealKey() string { return filepath.Join(d.run(), "seal-key") }

func (d *webDaemon) owner() (uint32, error) {
	if d.uid != nil {
		return d.uid()
	}
	return daemonUID()
}

func (d *webDaemon) ctl(ctx context.Context, verb string) error {
	if d.systemctl != nil {
		return d.systemctl(ctx, verb)
	}
	out, err := exec.CommandContext(ctx, "systemctl", verb, webDaemonUnit).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s %s: %w: %s", verb, webDaemonUnit, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *webDaemon) active(ctx context.Context) bool { return d.ctl(ctx, "is-active") == nil }

// stop stops sfwd when this server had started it. Without the settings file
// the unit does not start.
func (d *webDaemon) stop(ctx context.Context) error {
	d.started = false
	if _, err := os.Lstat(d.env()); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := d.ctl(ctx, "stop"); err != nil {
		// A removed package has no unit to stop; web.db's lock still
		// refuses a copy while a daemon runs.
		if d.active(ctx) {
			return fmt.Errorf("%w: %w", errWebDaemon, err)
		}
		logsub.Warnf(logsub.Web, "cluster app web: %v", err)
	}
	if err := os.Remove(d.sealKey()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(d.env()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// webDaemonSocket is the management socket sfcd opens for sfwd in dir.
func webDaemonSocket(dir string) string { return filepath.Join(dir, "sfcdp.sock") }

// daemonUID is the user the sfwd package made.
func daemonUID() (uint32, error) {
	u, err := user.Lookup(webDaemonUser)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(u.Uid, 10, 31)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("user %s: uid %q is not a non-root uid", webDaemonUser, u.Uid)
	}
	return uint32(n), nil
}

// stopWeb removes the web from this server, as container and as daemon.
func (r *Runtime) stopWeb(ctx context.Context) error {
	return errors.Join(r.clusterApps.owner.Set(ctx, clusterapp.Web, nil), r.clusterApps.daemon.stop(ctx))
}

// runWebDaemon keeps sfwd running with the web's current data and gives the
// loopback address its direct listener is on.
func (r *Runtime) runWebDaemon(ctx context.Context, web config.ClusterAppWeb) (netip.AddrPort, error) {
	if err := r.clusterApps.owner.Set(ctx, clusterapp.Web, nil); err != nil {
		return netip.AddrPort{}, err
	}
	d := &r.clusterApps.daemon
	uid, err := d.owner()
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: %w", errWebDaemon, err)
	}
	dir := clusterAppDir(r.clusterApps.stateDir, clusterapp.Web)
	if err := switchWebData(dir, webSideDaemon, filepath.Join(dir, "data"), d.data(), int(uid), time.Now()); err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: hand the data to the daemon: %w", errWebDaemon, err)
	}
	if err := ownedDir(d.data(), int(uid)); err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: %w", errWebDaemon, err)
	}
	if err := os.MkdirAll(d.run(), 0755); err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: %w", errWebDaemon, err)
	}
	cluster := r.controlPolicy.Cluster
	env := []string{
		"SFC_WEB_SOCKET=" + webDaemonSocket(d.run()),
		"SFC_WEB_DAEMON_SOCKET=" + webDaemonLeaseSocket(d.run()),
		"SFC_WEB_CLUSTER=" + hex.EncodeToString(cluster[:]),
		"SFC_WEB_NODE=" + r.installation.record.Root.Self.ID,
		"SFC_WEB_NODE_KEY=" + hex.EncodeToString(r.Identity.Public[:]),
		"SFC_WEB_DATA_DIR=" + d.data(),
		"SFC_WEB_LISTEN=127.0.0.1:" + strconv.Itoa(webDaemonPort),
		"SFC_WEB_DIRECT_LISTEN=127.0.0.1:" + strconv.Itoa(webDaemonDirectPort),
	}
	if web.SealKeyFile != "" {
		if err := ownedCopy(web.SealKeyFile, d.sealKey(), int(uid)); err != nil {
			return netip.AddrPort{}, fmt.Errorf("cluster app web: %w: %w", errClusterAppSealKey, err)
		}
		env = append(env, "SFC_WEB_SEAL_KEY_FILE="+d.sealKey())
	}
	changed, err := writeChanged(d.env(), []byte(strings.Join(env, "\n")+"\n"))
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: %w", errWebDaemon, err)
	}
	switch {
	case changed || !d.started:
		// a restart also takes a new package's binary after an upgrade
		err = d.ctl(ctx, "restart")
	case !d.active(ctx):
		err = d.ctl(ctx, "start")
	}
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: %w", errWebDaemon, err)
	}
	d.started = true
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), webDaemonDirectPort), nil
}

// leaveWebDaemon runs before the container: the daemon stops and, when its
// data is current, hands it back.
func (r *Runtime) leaveWebDaemon(ctx context.Context, web config.ClusterAppWeb) error {
	d := &r.clusterApps.daemon
	if err := d.stop(ctx); err != nil {
		return err
	}
	dir := clusterAppDir(r.clusterApps.stateDir, clusterapp.Web)
	uid := web.UID
	if uid == 0 {
		uid = clusterapp.DefaultUID
	}
	if err := switchWebData(dir, webSideContainer, d.data(), filepath.Join(dir, "data"), int(uid), time.Now()); err != nil {
		return fmt.Errorf("%w: take the data back from the daemon: %w", errWebDaemon, err)
	}
	return nil
}

// writeChanged replaces path (0644, root's) when its content differs.
func writeChanged(path string, data []byte) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && slices.Equal(old, data) {
		return false, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

// webSide is the side whose data is current; a server that never switched
// runs the container.
func webSide(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "side"))
	if errors.Is(err, fs.ErrNotExist) {
		return webSideContainer, nil
	}
	if err != nil {
		return "", err
	}
	switch s := strings.TrimSpace(string(raw)); s {
	case webSideContainer, webSideDaemon:
		return s, nil
	default:
		return "", fmt.Errorf("%s: unknown side %q", filepath.Join(dir, "side"), s)
	}
}

// webSwitchStep is called between the steps of a switch (tests stop it there).
var webSwitchStep = func(string) error { return nil }

// switchWebData makes side current: unless it already is, the other side's
// web data (web.db, the sealed folder, a staged restore) is copied from
// "from" to "to". What "to" held is kept beside it, the last webDataKept of
// each. A stop at any point leaves the marker on the old side, and the next
// pass copies again.
func switchWebData(dir, side, from, to string, uid int, now time.Time) error {
	current, err := webSide(dir)
	if err != nil || current == side {
		return err
	}
	db := filepath.Join(from, "web.db")
	switch _, err := os.Lstat(db); {
	case errors.Is(err, fs.ErrNotExist):
		// the old side never ran: the new one keeps what it has
	case err != nil:
		return err
	default:
		if err := copyWebData(from, to, uid, now); err != nil {
			return err
		}
	}
	if err := webSwitchStep("copied"); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if _, err := writeChanged(filepath.Join(dir, "side"), []byte(side+"\n")); err != nil {
		return err
	}
	if err := syncPath(dir); err != nil {
		return err
	}
	logsub.Warnf(logsub.Web, "cluster app web: the %s now holds the current web data (copied from %s)", side, from)
	return nil
}

func copyWebData(from, to string, uid int, now time.Time) error {
	if err := ownedDir(to, uid); err != nil {
		return err
	}
	// Both copies are complete before anything of "to" is renamed.
	db := filepath.Join(to, "web.db")
	if err := copyWebDB(filepath.Join(from, "web.db"), db+".tmp", uid); err != nil {
		return err
	}
	secrets := filepath.Join(to, "secrets")
	hasSecrets, err := copySealedFolder(filepath.Join(from, "secrets"), secrets+".tmp", uid)
	if err != nil {
		return err
	}
	// The restore staged on the old side waits for the new side's start.
	restore := filepath.Join(to, "web.db.restore")
	hasRestore := false
	switch _, err := os.Lstat(filepath.Join(from, "web.db.restore")); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := copyOwned(filepath.Join(from, "web.db.restore"), restore+".tmp", uid); err != nil {
			return err
		}
		hasRestore = true
	}
	if err := webSwitchStep("staged"); err != nil {
		return err
	}
	stamp := now.UTC().Format("20060102-150405.000000000")
	for _, name := range []string{db, secrets, restore} {
		if err := os.Rename(name, name+webAsideMark+stamp); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := pruneAside(name); err != nil {
			return err
		}
	}
	if err := webSwitchStep("aside"); err != nil {
		return err
	}
	if err := os.Rename(db+".tmp", db); err != nil {
		return err
	}
	if hasSecrets {
		if err := os.Rename(secrets+".tmp", secrets); err != nil {
			return err
		}
	}
	if hasRestore {
		if err := os.Rename(restore+".tmp", restore); err != nil {
			return err
		}
	}
	return syncPath(to)
}

// copyWebDB copies a consistent web.db. It fails while a process has the file
// open for writing.
func copyWebDB(src, dst string, uid int) error {
	if err := regularFile(src); err != nil {
		return err
	}
	db, err := bolt.Open(src, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return fmt.Errorf("%s is still open: %w", src, err)
	}
	defer db.Close()
	return db.View(func(tx *bolt.Tx) error {
		return writeOwned(dst, uid, func(w io.Writer) error {
			_, err := tx.WriteTo(w)
			return err
		})
	})
}

// copySealedFolder copies the regular files of the sealed folder. The source
// belongs to the web's own user, so links are refused, not followed.
func copySealedFolder(src, dst string, uid int) (bool, error) {
	if err := os.RemoveAll(dst); err != nil {
		return false, err
	}
	info, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s is not a directory", src)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return false, err
	}
	// dst's directory belongs to the web's user: the new folder is given
	// to it through a descriptor, never by path.
	if err := os.Mkdir(dst, 0700); err != nil {
		return false, err
	}
	d, err := os.OpenFile(dst, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false, err
	}
	defer d.Close()
	if err := d.Chown(uid, uid); err != nil {
		return false, err
	}
	for _, e := range entries {
		if err := copyOwned(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name()), uid); err != nil {
			return false, err
		}
	}
	return true, syncPath(dst)
}

func regularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	return nil
}

func copyOwned(src, dst string, uid int) error {
	f, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", src)
	}
	return writeOwned(dst, uid, func(w io.Writer) error {
		_, err := io.Copy(w, f)
		return err
	})
}

// writeOwned writes a new synced file at dst, owned by uid, mode 0600.
func writeOwned(dst string, uid int, write func(io.Writer) error) error {
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = write(f)
	if err == nil {
		err = f.Chown(uid, uid)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func pruneAside(name string) error {
	entries, err := os.ReadDir(filepath.Dir(name))
	if err != nil {
		return err
	}
	var old []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), filepath.Base(name)+webAsideMark) {
			old = append(old, e.Name())
		}
	}
	slices.Sort(old) // the names end in the time
	for ; len(old) > webDataKept; old = old[1:] {
		if err := os.RemoveAll(filepath.Join(filepath.Dir(name), old[0])); err != nil {
			return err
		}
	}
	return nil
}

func syncPath(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
