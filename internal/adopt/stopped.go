// SPDX-License-Identifier: Apache-2.0

package adopt

import (
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

// RootInfo is what a probe saw of a state root.
type RootInfo struct {
	Exists bool
	// LockMissing: no node.lock. A daemon that is running may have had it
	// unlinked, so this is never proof of a stop.
	LockMissing bool
	// Held names the first lock file a running daemon holds: node.lock, or
	// a bbolt database (which bbolt flocks while open) under control/.
	Held string
}

// dbFiles are the databases an old daemon holds open under its root.
var dbFiles = []string{"control/fsm.db", "control/raft.db", "installation.db"}

// Probe is what the stopped-proof looks at, so tests use a fake.
type Probe interface {
	// RootState reports the state root's lock files. It never creates or
	// changes anything.
	RootState(root string) (RootInfo, error)
	// SocketLive says whether something answers on the unix socket path.
	SocketLive(path string) (bool, error)
}

// OSProbe is the real Probe.
type OSProbe struct{}

// flockHeld opens path read only and tries a non-blocking exclusive flock;
// success is released at once. absent: there is no such file.
func flockHeld(path string) (held, absent bool, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, true, nil
	}
	if err != nil {
		return false, false, err
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return true, false, nil
		}
		return false, false, err
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return false, false, nil
}

// RootState looks at node.lock and the bbolt databases under control/.
func (OSProbe) RootState(root string) (RootInfo, error) {
	info, err := os.Stat(root)
	if errors.Is(err, os.ErrNotExist) {
		return RootInfo{}, nil
	}
	if err != nil {
		return RootInfo{}, err
	}
	if !info.IsDir() {
		return RootInfo{}, fmt.Errorf("%s is not a directory", root)
	}
	out := RootInfo{Exists: true}
	for _, name := range append([]string{"node.lock"}, dbFiles...) {
		held, absent, err := flockHeld(filepath.Join(root, name))
		switch {
		case err != nil:
			return out, fmt.Errorf("%s: %w", name, err)
		case held:
			out.Held = name
			return out, nil
		case absent && name == "node.lock":
			out.LockMissing = true
		}
	}
	return out, nil
}

// SocketLive dials the socket with a short timeout: a refused connection or a
// missing file means nothing is listening (a stale socket file is not a
// running daemon).
func (OSProbe) SocketLive(path string) (bool, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = c.Close()
		return true, nil
	}
	var op *net.OpError
	if errors.As(err, &op) && (errors.Is(op.Err, os.ErrNotExist) || errors.Is(err, unix.ECONNREFUSED)) {
		return false, nil
	}
	return false, err
}

// Binding says which new cluster and which bundle a check is for.
type Binding struct{ Cluster, ExportDigest [32]byte }

// StoppedValue is the value a stopped old cluster of root is expected to be
// seen as: what an ok old-cluster-stopped Check carries as Expect and Observed.
// The sockets the proof asked about are part of it (see Sockets of Check).
func StoppedValue(root string, sockets ...string) [32]byte {
	return stoppedValue(root, NormalSockets(sockets))
}

// NormalSockets is sockets sorted, without duplicates: the form a proof signs.
func NormalSockets(sockets []string) []string {
	out := slices.Clone(sockets)
	slices.Sort(out)
	return slices.Compact(out)
}

// stoppedValue is the one value a stopped old cluster is expected and seen
// as; it binds the claim to the root and to the sockets asked about.
func stoppedValue(root string, sockets []string) [32]byte {
	h := sha256.New()
	h.Write([]byte("old-cluster-stopped\x00" + root))
	for _, s := range sockets {
		h.Write([]byte("\x00" + s))
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Old names the old cluster on this node as the bundle does: its state root
// and the local sockets it listens on. Self is the new daemon that asks: its
// own root and sockets. The new daemon's lock and sockets never count as the
// old cluster running: a socket path both name is skipped (the new daemon
// could not have bound it while the old one listened, so its being served
// there is itself the evidence), and an old root that is the new root is
// refused, because then the old state must have been moved aside first.
type Old struct {
	Root    string
	Sockets []string
}
type Self struct {
	Root    string
	Sockets []string
}

// ProveOldClusterStopped says, signed by node, whether the old cluster that
// owns the state root is stopped on this node: its node.lock is free and none
// of its sockets answers. Two clusters must never write one disk, so anything
// else is refused with the reason: absent (no such root), running, unreadable.
func ProveOldClusterStopped(p Probe, old Old, self Self, bind Binding, now time.Time, key ed25519.PrivateKey, node [32]byte) Check {
	root, sockets := old.Root, NormalSockets(old.Sockets)
	c := Check{Kind: KindOldClusterStop, Subject: root, Sockets: sockets, Cluster: bind.Cluster, ExportDigest: bind.ExportDigest, Expect: stoppedValue(root, sockets), At: now.Unix()}
	refuse := func(reason, format string, args ...any) Check {
		c.Verdict, c.Reason = VerdictRefused, reason+": "+fmt.Sprintf(format, args...)
		return Sign(c, key, node)
	}
	if root == "" || !filepath.IsAbs(root) {
		return refuse(ReasonUnsupported, "the old state root %q is not an absolute path", root)
	}
	if sameRoot(root, self.Root) {
		return refuse(ReasonUnsupported, "the old state root %s is this daemon's own: move the old state aside before the cutover", root)
	}
	info, err := p.RootState(root)
	switch {
	case err != nil:
		return refuse(ReasonUnreadable, "the old state root: %v", err)
	case !info.Exists:
		return refuse(ReasonAbsent, "no state root at %s", root)
	case info.Held != "":
		return refuse(ReasonRunning, "a process holds %s/%s", root, info.Held)
	case info.LockMissing:
		// A running daemon's lock file may have been unlinked, so a missing
		// one proves nothing; a root that never ran is a different adopt.
		return refuse(ReasonUnreadable, "%s/node.lock is missing: that is not proof the daemon stopped", root)
	}
	for _, s := range sockets {
		if slices.Contains(self.Sockets, s) {
			continue // the new daemon's own socket
		}
		live, err := p.SocketLive(s)
		switch {
		case err != nil:
			return refuse(ReasonUnreadable, "socket %s: %v", s, err)
		case live:
			return refuse(ReasonRunning, "something answers on %s", s)
		}
	}
	c.Observed = stoppedValue(root, sockets)
	return Sign(c, key, node)
}

// sameRoot says whether a and b are one directory: by os.SameFile after
// resolving symlinks when both exist, else by their cleaned paths.
func sameRoot(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, ea := filepath.EvalSymlinks(a)
	rb, eb := filepath.EvalSymlinks(b)
	if ea != nil || eb != nil {
		return false
	}
	ia, ea := os.Stat(ra)
	ib, eb := os.Stat(rb)
	return ea == nil && eb == nil && os.SameFile(ia, ib)
}
