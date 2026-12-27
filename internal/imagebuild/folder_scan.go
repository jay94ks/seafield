// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
)

// Folder is a local folder opened for sending. Close it after the send.
type Folder struct {
	List FolderList

	root  *os.Root
	paths map[[32]byte]string
}

func (f *Folder) Close() error { return f.root.Close() }

// ScanFolder lists the folder at dir for a build with dockerfile, leaving out
// what <dockerfile>.dockerignore excludes, or .dockerignore when there is no
// such file. The Dockerfile and the ignore files are always listed. limit is
// the largest total file size.
func ScanFolder(ctx context.Context, dir, dockerfile string, limit int64) (*Folder, error) {
	if !ContextPath(dockerfile) {
		return nil, fmt.Errorf("the Dockerfile path %q must be a relative path inside the folder", dockerfile)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("cannot open the folder %s", dir)
	}
	folder := &Folder{root: root, paths: map[[32]byte]string{}}
	ok := false
	defer func() {
		if !ok {
			_ = root.Close()
		}
	}()
	matcher, err := folderIgnore(root, dockerfile)
	if err != nil {
		return nil, err
	}
	keep := func(name string) bool {
		return name == dockerfile || name == dockerfile+".dockerignore" || name == ".dockerignore"
	}
	var total int64
	// Directories that an exclusion pattern may re-include from are walked
	// but listed only once something under them is.
	excluded := map[string]bool{}
	listed := map[string]bool{".": true}
	var add func(FolderEntry) error
	add = func(e FolderEntry) error {
		if parent := path.Dir(e.Path); !listed[parent] {
			if err := add(FolderEntry{Path: parent, Kind: FolderDirectory}); err != nil {
				return err
			}
		}
		if len(folder.List) >= MaxFolderEntries {
			return fmt.Errorf("the folder has more than %d entries; exclude some in .dockerignore", MaxFolderEntries)
		}
		if e.Kind == FolderDirectory {
			listed[e.Path] = true
		}
		folder.List = append(folder.List, e)
		return nil
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return fmt.Errorf("cannot read %s", name)
		}
		if name == "." {
			return nil
		}
		skip := false
		if matcher != nil && !keep(name) {
			match, err := matcher.MatchesOrParentMatches(name)
			if err != nil {
				return fmt.Errorf(".dockerignore: %w", err)
			}
			skip = match
		}
		if d.IsDir() {
			if skip {
				if !matcher.Exclusions() && !strings.HasPrefix(dockerfile, name+"/") {
					return fs.SkipDir
				}
				excluded[name] = true
				return nil
			}
			if !ContextPath(name) {
				return fmt.Errorf("%q cannot be sent: the name has a colon, backslash or control character, or is too long", name)
			}
			return add(FolderEntry{Path: name, Kind: FolderDirectory})
		}
		if skip {
			return nil
		}
		if !ContextPath(name) {
			return fmt.Errorf("%q cannot be sent: the name has a colon, backslash or control character, or is too long", name)
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := root.Readlink(name)
			if err != nil {
				return fmt.Errorf("cannot read the link %s", name)
			}
			if !utf8.ValidString(target) {
				return fmt.Errorf("the link %s cannot be sent: its target is not UTF-8", name)
			}
			return add(FolderEntry{Path: name, Kind: FolderLink, Target: target})
		case d.Type().IsRegular():
			e := FolderEntry{Path: name, Kind: FolderFile}
			file, err := root.Open(name)
			if err != nil {
				return fmt.Errorf("cannot open %s", name)
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("cannot read %s", name)
			}
			e.Size, e.Executable = info.Size(), info.Mode()&0o111 != 0
			if e.Size > limit-total {
				return fmt.Errorf("the folder is larger than the build limit of %d bytes; exclude some of it in .dockerignore", limit)
			}
			total += e.Size
			hash := sha256.New()
			if n, err := io.Copy(hash, file); err != nil || n != e.Size {
				return fmt.Errorf("%s changed while it was read", name)
			}
			copy(e.Digest[:], hash.Sum(nil))
			folder.paths[e.Digest] = name
			return add(e)
		}
		return nil // sockets, pipes and devices are not part of a build context
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(folder.List, func(a, b FolderEntry) int { return strings.Compare(a.Path, b.Path) })
	if e, found := folder.List.Entry(dockerfile); !found || e.Kind != FolderFile {
		return nil, fmt.Errorf("no file %s in %s", dockerfile, dir)
	}
	if _, err := folder.List.Check(limit); err != nil {
		return nil, fmt.Errorf("the folder cannot be sent: %w", err)
	}
	ok = true
	return folder, nil
}

func folderIgnore(root *os.Root, dockerfile string) (*patternmatcher.PatternMatcher, error) {
	name := dockerfile + ".dockerignore"
	file, err := root.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		name = ".dockerignore"
		file, err = root.Open(name)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot open %s", name)
	}
	defer file.Close()
	patterns, err := ignorefile.ReadAll(io.LimitReader(file, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(patterns) == 0 {
		return nil, nil
	}
	matcher, err := patternmatcher.New(patterns)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return matcher, nil
}

// ReadFile returns the content of the listed file at name.
func (f *Folder) ReadFile(name string) ([]byte, error) {
	e, ok := f.List.Entry(name)
	if !ok || e.Kind != FolderFile || e.Size > MaxDockerfileBytes {
		return nil, fmt.Errorf("%s: no file of at most %d bytes in the folder", name, MaxDockerfileBytes)
	}
	body, err := f.root.ReadFile(f.paths[e.Digest])
	if err != nil || int64(len(body)) != e.Size || sha256.Sum256(body) != e.Digest {
		return nil, fmt.Errorf("%s changed while it was read", name)
	}
	return body, nil
}
