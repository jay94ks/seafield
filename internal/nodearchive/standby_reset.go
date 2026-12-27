// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ResetOptions is the standby reset of one node.
type ResetOptions struct {
	Host Host
	// StateDir is the standby's own state directory (node.yaml's), never the
	// old cluster's.
	StateDir string
	// Unit is the standby's systemd unit; it has to be stopped.
	Unit string
	Now  func() time.Time
}

// ResetStandby empties the standby cluster's state on this node so that the
// whole new export can be imported again as a first import: its state
// directory is moved aside (never deleted) and an empty one with the same mode
// and owner takes its place; the cluster is then initialised and joined again
// and the bundle imported from the start. It touches nothing else: not the old
// cluster's state directory, units or containers.
//
// It refuses, naming why, when the directory carries no cutover marker (it is
// not a standby's, or the cutover is closed and the cluster holds real
// workloads and volumes), when the standby's unit still runs, and when the
// directory is, or holds, a mount of its own. It returns the directory the
// old state was moved to.
func ResetStandby(o ResetOptions) (string, error) {
	dir := filepath.Clean(o.StateDir)
	if !filepath.IsAbs(dir) || dir == "/" || o.Unit == "" || o.Host == nil {
		return "", errors.New("standby reset: it needs the standby's absolute state directory and its unit")
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("standby reset: %s is not a directory: it was not emptied", dir)
	}
	switch marker, err := ReadCutover(dir); {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("standby reset: %s has no %s marker: it is not a standby's state, or the cutover is closed and the cluster holds real workloads and volumes; it is never emptied", dir, CutoverMarker)
	case err != nil:
		return "", fmt.Errorf("standby reset: the %s marker of %s cannot be read (%v): it is never emptied on a guess", CutoverMarker, dir, err)
	case marker == CutoverSwitched:
		return "", fmt.Errorf("standby reset: %s: %w (its %s marker says %q): it holds a cluster in service and is never emptied", dir, ErrSwitched, CutoverMarker, marker)
	case marker != CutoverOpen:
		return "", fmt.Errorf("standby reset: the %s marker of %s says %q, not %q: it is never emptied on a guess", CutoverMarker, dir, marker, CutoverOpen)
	}
	if on, err := o.Host.Active(o.Unit); err != nil || on {
		return "", fmt.Errorf("standby reset: the unit %s is running or cannot be asked (%v): stop it first", o.Unit, err)
	}
	if mp, err := o.Host.IsMountPoint(dir); err != nil || mp {
		return "", fmt.Errorf("standby reset: %s is a mount point of its own: empty its contents by hand, nothing was moved", dir)
	}
	if mounts, err := o.Host.MountsBelow(dir); err != nil || len(mounts) > 0 {
		return "", fmt.Errorf("standby reset: %v are mounted below %s (or the mounts cannot be listed): unmount them, nothing was moved", mounts, dir)
	}
	aside := dir + ".reset-" + o.Now().UTC().Format("20060102T150405Z")
	if _, err := os.Lstat(aside); err == nil {
		return "", fmt.Errorf("standby reset: %s exists already: nothing was moved", aside)
	}
	if err := os.Rename(dir, aside); err != nil {
		return "", fmt.Errorf("standby reset: moving %s aside: %w", dir, err)
	}
	if err := os.Mkdir(dir, info.Mode().Perm()); err != nil {
		return aside, fmt.Errorf("standby reset: the old state is at %s, but %s could not be created: %w", aside, dir, err)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		if err := os.Lchown(dir, int(st.Uid), int(st.Gid)); err != nil {
			return aside, fmt.Errorf("standby reset: the old state is at %s; the new %s could not be given its owner: %w", aside, dir, err)
		}
	}
	return aside, nil
}
