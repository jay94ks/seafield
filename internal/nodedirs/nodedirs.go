// SPDX-License-Identifier: Apache-2.0

// Package nodedirs lists the sub-directories of one directory of this node
// for the web's "pick a folder" control. It is a read only, one level, names
// only view: no file content, size, owner or mode leaves the node, and
// nothing is cached or kept between calls.
package nodedirs

import (
	"errors"
	"path"
	"strings"
	"unicode/utf8"
)

const (
	// PageSize is how many entries one page carries.
	PageSize = 64
	// MaxRead bounds how many directory entries one call looks at; a larger
	// directory is reported as Truncated, never partly sorted silently.
	MaxRead = 4096
)

var (
	ErrPath     = errors.New("nodedirs: invalid or hidden path")
	ErrNotFound = errors.New("nodedirs: no such directory")
)

// Entry is one sub-directory. Mounted is true when another filesystem is
// mounted on it (it lies on another device than its parent).
type Entry struct {
	Name    string
	Mounted bool
}

// Page is one page of sub-directories, sorted by name. Next is the cursor
// for the following page ("" when this is the last).
type Page struct {
	Dirs      []Entry
	Next      string `json:",omitempty"`
	Truncated bool   `json:",omitempty"`
}

// hiddenRoots are never listed or entered: kernel and runtime trees whose
// content is not a place to keep data.
var hiddenRoots = []string{"/proc", "/sys", "/dev", "/run"}

func within(root, p string) bool { return p == root || strings.HasPrefix(p, root+"/") }

// Hidden reports whether p is one of the always hidden trees or inside one of
// the extra paths (the daemon's own state directory).
func Hidden(p string, extra []string) bool {
	for _, r := range hiddenRoots {
		if within(r, p) {
			return true
		}
	}
	for _, r := range extra {
		if r != "" && within(r, p) {
			return true
		}
	}
	return false
}

// Valid reports whether p is an absolute, clean path this package accepts.
func Valid(p string) bool {
	return len(p) >= 1 && len(p) <= 4096 && utf8.ValidString(p) && strings.HasPrefix(p, "/") && path.Clean(p) == p && !strings.ContainsAny(p, "\x00\r\n")
}

// Request is one listing question over SFCP NodeDirs.
type Request struct {
	Schema uint8
	Path   string
	After  string `json:",omitempty"`
}

// Valid reports whether the request is well formed.
func (r Request) Valid() bool {
	return r.Schema == 1 && Valid(r.Path) && len(r.After) <= 255 && !strings.ContainsAny(r.After, "/\x00")
}

// Reply codes. A listing that cannot be given is answered with a code, never
// an error text from the host.
const (
	CodeInvalid  = "invalid"
	CodeNotFound = "not-found"
	CodeFailed   = "failed"
)

// Reply answers a Request: the page, or Code when there is none.
type Reply struct {
	Schema uint8
	Page   Page   `json:",omitempty"`
	Code   string `json:",omitempty"`
}
