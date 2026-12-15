// SPDX-License-Identifier: Apache-2.0

package nodedirs

import (
	"errors"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// List returns one page of the sub-directories of dir that sort after the
// cursor. Symbolic links are neither followed nor listed. hidden are extra
// paths (such as the state directory) that are neither entered nor listed.
func List(dir, after string, hidden []string) (Page, error) {
	if !Valid(dir) || Hidden(dir, hidden) || len(after) > 255 || strings.ContainsAny(after, "/\x00") {
		return Page{}, ErrPath
	}
	fd, err := unix.Openat2(unix.AT_FDCWD, dir, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS})
	if err != nil {
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			return Page{}, ErrNotFound
		}
		return Page{}, err
	}
	f := os.NewFile(uintptr(fd), dir)
	defer f.Close()
	var parent unix.Stat_t
	if err = unix.Fstat(fd, &parent); err != nil {
		return Page{}, err
	}
	entries, err := f.ReadDir(MaxRead + 1)
	if err != nil && len(entries) == 0 && !errors.Is(err, io.EOF) {
		return Page{}, err
	}
	truncated := len(entries) > MaxRead
	if truncated {
		entries = entries[:MaxRead]
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var page Page
	page.Truncated = truncated
	for _, e := range entries {
		name := e.Name()
		if name <= after && after != "" {
			continue
		}
		if !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n") || Hidden(path.Join(dir, name), hidden) {
			continue
		}
		var st unix.Stat_t
		if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR {
			continue
		}
		if len(page.Dirs) == PageSize {
			page.Next = page.Dirs[len(page.Dirs)-1].Name
			break
		}
		page.Dirs = append(page.Dirs, Entry{Name: name, Mounted: st.Dev != parent.Dev})
	}
	return page, nil
}
