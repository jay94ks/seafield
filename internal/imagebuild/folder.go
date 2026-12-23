// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// A folder build sends a local folder to the builder node: first the list of
// its entries, then only the file contents the node does not already hold.

// Folder entry kinds.
const (
	FolderFile uint8 = iota + 1
	FolderDirectory
	FolderLink
)

const (
	// MaxFolderEntries bounds the entries of one folder.
	MaxFolderEntries = 65_536
	// maxFolderListBytes bounds the path and link target bytes of one list.
	maxFolderListBytes = 8 << 20
)

// FolderEntry is one entry of a folder. Links are stored as links and never
// followed.
type FolderEntry struct {
	Path       string
	Kind       uint8
	Executable bool     `json:",omitempty"`
	Size       int64    `json:",omitempty"`
	Digest     [32]byte `json:",omitzero"`
	Target     string   `json:",omitempty"`
}

func (e FolderEntry) valid() bool {
	if !ContextPath(e.Path) {
		return false
	}
	switch e.Kind {
	case FolderFile:
		return e.Size >= 0 && e.Size <= MaxExpandedBytes && e.Digest != ([32]byte{}) && e.Target == ""
	case FolderDirectory:
		return !e.Executable && e.Size == 0 && e.Digest == ([32]byte{}) && e.Target == ""
	case FolderLink:
		// A target that is not UTF-8 would be changed on the way.
		return !e.Executable && e.Size == 0 && e.Digest == ([32]byte{}) && e.Target != "" && len(e.Target) <= 4096 && utf8.ValidString(e.Target) && !strings.ContainsRune(e.Target, 0)
	}
	return false
}

// FolderList is the entries of one folder, sorted by path. Every parent of an
// entry is a directory entry of the list, so no path passes through a link.
type FolderList []FolderEntry

// Check validates the list against limit, the largest total file size, and
// returns that total. A valid list over the limit is ErrTooLarge.
func (l FolderList) Check(limit int64) (int64, error) {
	if len(l) == 0 || len(l) > MaxFolderEntries {
		return 0, ErrInvalid
	}
	var total int64
	listed := 0
	directories := map[string]bool{".": true}
	sizes := map[[32]byte]int64{}
	for i, e := range l {
		listed += len(e.Path) + len(e.Target)
		if !e.valid() || listed > maxFolderListBytes || i > 0 && l[i-1].Path >= e.Path || !directories[path.Dir(e.Path)] {
			return 0, ErrInvalid
		}
		switch e.Kind {
		case FolderDirectory:
			directories[e.Path] = true
		case FolderFile:
			if size, seen := sizes[e.Digest]; seen && size != e.Size {
				return 0, ErrInvalid
			}
			sizes[e.Digest] = e.Size
			// total stops growing past the limit, so it cannot overflow.
			if total <= limit {
				total += e.Size
			}
		}
	}
	if total > limit {
		return 0, ErrTooLarge
	}
	return total, nil
}

// Digest is the hash of the whole folder; the sender signs it.
func (l FolderList) Digest() [32]byte { return digestJSON("sfc-build-folder-1", l) }

// Entry returns the entry at name.
func (l FolderList) Entry(name string) (FolderEntry, bool) {
	i, ok := slices.BinarySearchFunc(l, name, func(e FolderEntry, name string) int { return strings.Compare(e.Path, name) })
	if !ok {
		return FolderEntry{}, false
	}
	return l[i], true
}

// FolderNeed is one file content the node asks for, from Offset to Size. The
// bytes of all needs, in order, form one stream that is cut into pieces.
type FolderNeed struct {
	Digest       [32]byte
	Offset, Size int64
}

// validNeeds reports whether needs asks only for contents of list, each once.
func validNeeds(list FolderList, needs []FolderNeed) bool {
	sizes := map[[32]byte]int64{}
	for _, e := range list {
		if e.Kind == FolderFile {
			sizes[e.Digest] = e.Size
		}
	}
	for _, n := range needs {
		size, ok := sizes[n.Digest]
		if !ok || size != n.Size || n.Offset < 0 || n.Offset >= n.Size {
			return false
		}
		delete(sizes, n.Digest)
	}
	return true
}
