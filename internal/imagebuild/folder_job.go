// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/nodestorage"
)

// FolderInput is the input of a job that builds a received folder: it takes
// the place of an upload's Scope and Seal. Such a job belongs to no build
// context and is recorded on the builder node only.
type FolderInput struct {
	Digest  [32]byte
	Entries uint32
	Bytes   int64
	// Root is the node storage root of the folder store and the workspace.
	Root          nodestorage.Reference
	Dockerfile    string
	ExpandedLimit int64
}

func (f FolderInput) valid(cluster [32]byte) bool {
	return f.Digest != ([32]byte{}) && f.Entries > 0 && f.Entries <= MaxFolderEntries && f.Bytes >= 0 && f.ExpandedLimit > 0 && f.ExpandedLimit <= MaxExpandedBytes && f.Bytes <= f.ExpandedLimit && f.Root.Validate() == nil && f.Root.Cluster == cluster && ContextPath(f.Dockerfile)
}

// followFolder returns the file at name, following links only while they stay
// inside the folder.
func followFolder(list FolderList, name string) (FolderEntry, error) {
	refuse := func(why string) (FolderEntry, error) {
		return FolderEntry{}, fmt.Errorf("%w: %s %s", ErrInvalid, name, why)
	}
	at, rest := ".", strings.Split(name, "/")
	for hops := 0; len(rest) > 0; {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if at == "." {
				return refuse("leaves the folder through a link")
			}
			at = path.Dir(at)
			continue
		}
		at = path.Join(at, part)
		e, ok := list.Entry(at)
		if !ok {
			return refuse("is not in the folder")
		}
		if e.Kind == FolderLink {
			if hops++; hops > 40 {
				return refuse("goes through too many links")
			}
			if path.IsAbs(e.Target) {
				return refuse("is a link to an absolute path")
			}
			at = path.Dir(at)
			rest = append(strings.Split(e.Target, "/"), rest...)
		}
	}
	if e, ok := list.Entry(at); ok && e.Kind == FolderFile {
		return e, nil
	}
	return refuse("is not a regular file")
}

// CheckFolderControls refuses a folder whose Dockerfile is not a regular file
// of it, or whose ignore file is read through a link that leaves it.
func CheckFolderControls(list FolderList, dockerfile string) (FolderEntry, error) {
	file, ok := list.Entry(dockerfile)
	if !ok || file.Kind != FolderFile {
		return FolderEntry{}, fmt.Errorf("%w: %s is not a regular file of the folder", ErrInvalid, dockerfile)
	}
	for _, name := range []string{dockerfile + ".dockerignore", ".dockerignore"} {
		if _, ok := list.Entry(name); ok {
			if _, err := followFolder(list, name); err != nil {
				return FolderEntry{}, err
			}
		}
	}
	return file, nil
}

// ReadDockerfile returns the Dockerfile of a completed transfer.
func (r *FolderReceive) ReadDockerfile(dockerfile string) ([]byte, error) {
	e, err := CheckFolderControls(r.list, dockerfile)
	if err != nil {
		return nil, err
	}
	if e.Size > MaxDockerfileBytes {
		return nil, fmt.Errorf("%w: %s is larger than %d bytes", ErrTooLarge, dockerfile, MaxDockerfileBytes)
	}
	var out strings.Builder
	if err := r.copyVerified(&out, e); err != nil {
		return nil, err
	}
	return []byte(out.String()), nil
}

// copyVerified writes the content of e and hashes it on the way: a damaged one
// is removed and reported as ErrDigest, so the next send brings it again.
func (r *FolderReceive) copyVerified(w io.Writer, e FolderEntry) error {
	in, err := r.Open(e.Digest)
	if err != nil {
		return err
	}
	defer in.Close()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, hash), io.LimitReader(in, e.Size+1))
	if err != nil {
		return ErrStorage
	}
	if n != e.Size || [32]byte(hash.Sum(nil)) != e.Digest {
		if err := r.store.root.Remove(objectName(e.Digest)); err != nil {
			return errors.Join(ErrDigest, ErrStorage)
		}
		return fmt.Errorf("%w: %s", ErrDigest, e.Path)
	}
	return nil
}

// WriteContextTAR writes the folder of a completed transfer as the build
// container's context. Links stay links. The output of a failed call is not a
// staged context.
func (r *FolderReceive) WriteContextTAR(ctx context.Context, input FolderInput, output io.Writer) error {
	if ctx == nil || output == nil || !r.Complete() || r.list.Digest() != input.Digest {
		return ErrInvalid
	}
	if _, err := CheckFolderControls(r.list, input.Dockerfile); err != nil {
		return err
	}
	tw := tar.NewWriter(output)
	header := func(name string, kind byte, mode, size int64, target string) error {
		return tw.WriteHeader(&tar.Header{Name: name, Typeflag: kind, Mode: mode, Size: size, Linkname: target, ModTime: time.Unix(0, 0), Format: tar.FormatPAX})
	}
	if err := header("context/", tar.TypeDir, 0o555, 0, ""); err != nil {
		return err
	}
	for _, e := range r.list {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		switch e.Kind {
		case FolderDirectory:
			err = header("context/"+e.Path+"/", tar.TypeDir, 0o555, 0, "")
		case FolderLink:
			err = header("context/"+e.Path, tar.TypeSymlink, 0o777, 0, e.Target)
		case FolderFile:
			mode := int64(0o444)
			if e.Executable {
				mode = 0o555
			}
			if err = header("context/"+e.Path, tar.TypeReg, mode, e.Size, ""); err == nil {
				err = r.copyVerified(tw, e)
			}
		}
		if err != nil {
			return err
		}
	}
	return tw.Close()
}
