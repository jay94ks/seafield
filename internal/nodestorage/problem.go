// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"errors"
	"io/fs"
	"syscall"
)

// Problem is why the owner node cannot use a storage root right now, as a
// bounded code a screen can show. It is node-local and never stored in Raft.
type Problem struct {
	Code string
	At   int64 // Unix seconds of the failed check
}

// Problem codes.
const (
	ProblemPathMissing  = "path-missing"           // the directory does not exist
	ProblemNotDirectory = "not-directory"          // the path is a file, not a directory
	ProblemSymlink      = "symlink"                // the path goes through a symbolic link
	ProblemPermission   = "permission-denied"      // sfcd may not open the directory
	ProblemUnsupported  = "unsupported-filesystem" // not a filesystem with a stable directory identity (ext4)
	ProblemChanged      = "identity-changed"       // the directory is not the one registered (replaced or remounted)
	ProblemCheckFailed  = "check-failed"           // any other failure
)

// ProblemCode names err as one of the Problem codes.
func ProblemCode(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ProblemPathMissing
	case errors.Is(err, syscall.ENOTDIR):
		return ProblemNotDirectory
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.EXDEV):
		return ProblemSymlink
	case errors.Is(err, fs.ErrPermission):
		return ProblemPermission
	case errors.Is(err, ErrUnsupported):
		return ProblemUnsupported
	case errors.Is(err, ErrStorage):
		return ProblemChanged
	}
	return ProblemCheckFailed
}
