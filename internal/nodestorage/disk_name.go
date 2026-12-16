// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"errors"
	"path"
	"strings"
	"sync/atomic"
)

// ErrDiskMissing: the disk a "<name>:/path" root names is not known to this
// node or is not mounted now. It is a live fact of the node (a wait point for
// the caller), never a verdict on the declared path.
var ErrDiskMissing = errors.New("storage disk is missing or not mounted")

// DiskLookup returns the mount point of the managed disk or bundle called
// name, and whether it is mounted now. The node owns the answer: it reads
// its own records and mounts, so a remount is followed without any change
// to what the cluster stored.
type DiskLookup func(name string) (mount string, ok bool)

var diskLookup atomic.Pointer[DiskLookup]

// SetDiskLookup installs the node's disk name lookup (nil removes it).
func SetDiskLookup(f DiskLookup) {
	if f == nil {
		diskLookup.Store(nil)
		return
	}
	diskLookup.Store(&f)
}

// ValidDiskName is the shape of a managed disk or bundle name.
func ValidDiskName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// SplitDiskPath splits the declared form "<name>:" or "<name>:/clean/path".
// The name never starts with "/", so an absolute path is never this form.
func SplitDiskPath(p string) (name, rest string, ok bool) {
	i := strings.IndexByte(p, ':')
	if i <= 0 || len(p) > 4096 || !ValidDiskName(p[:i]) {
		return "", "", false
	}
	rest = p[i+1:]
	if rest == "" {
		return p[:i], "", true
	}
	if !filesystemPath(rest) || rest == "/" {
		return "", "", false
	}
	return p[:i], rest, true
}

// DiskPath reports whether p is the "<name>:/path" form.
func DiskPath(p string) bool {
	_, _, ok := SplitDiskPath(p)
	return ok
}

// ResolveRootPath is the one place a declared root path becomes a path on
// this node: an absolute path is returned as written, "<name>:/a/b" is the
// current mount point of that disk plus /a/b. A disk that is unknown or not
// mounted gives ErrDiskMissing.
func ResolveRootPath(p string) (string, error) {
	name, rest, ok := SplitDiskPath(p)
	if !ok {
		return p, nil
	}
	f := diskLookup.Load()
	if f == nil {
		return "", ErrDiskMissing
	}
	mount, found := (*f)(name)
	if !found || !filesystemPath(mount) || mount == "/" {
		return "", ErrDiskMissing
	}
	if rest == "" {
		return mount, nil
	}
	return path.Join(mount, rest), nil
}
