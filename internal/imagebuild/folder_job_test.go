// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func folderJobSpec(t *testing.T) JobSpec {
	spec, _ := testJobSpec(t)
	spec.Folder = &FolderInput{Digest: [32]byte{1}, Entries: 1, Bytes: 1, Root: spec.Scope.Root, Dockerfile: spec.Scope.Dockerfile, ExpandedLimit: spec.Scope.ExpandedLimit}
	spec.Scope, spec.Seal = UploadScope{}, SealReceipt{}
	spec.Version, spec.Number, spec.ContextRevision = [32]byte{}, 0, 0
	spec.Context.ID, spec.Context.Tags, spec.Commit = "", []string{"1.2"}, ""
	return spec
}

func TestFolderJobSpecHasExactlyOneInput(t *testing.T) {
	spec := folderJobSpec(t)
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	upload, _ := testJobSpec(t)
	if CacheIdentity(spec) == CacheIdentity(upload) {
		t.Fatal("a folder build shares a context's cache")
	}
	other := spec.Own()
	other.Folder.Dockerfile, other.Context.Dockerfile = "other.Dockerfile", "other.Dockerfile"
	if CacheIdentity(spec) == CacheIdentity(other) {
		t.Fatal("two Dockerfiles share a cache")
	}
	for name, change := range map[string]func(*JobSpec){
		"neither":     func(s *JobSpec) { s.Folder = nil },
		"both":        func(s *JobSpec) { s.Scope, s.Seal = upload.Scope, upload.Seal },
		"a seal":      func(s *JobSpec) { s.Seal.Signature = []byte{1} },
		"a version":   func(s *JobSpec) { s.Number = 1 },
		"a context":   func(s *JobSpec) { s.Context.ID = "folder" },
		"version tag": func(s *JobSpec) { s.Context.Tags = []string{"{version}"} },
		"too large":   func(s *JobSpec) { s.Folder.Bytes = s.Policy.WorkspaceBytes + 1 },
	} {
		changed := spec.Own()
		change(&changed)
		if changed.Validate() == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestFolderControlsStayInsideTheFolder(t *testing.T) {
	file := func(name string) FolderEntry {
		return FolderEntry{Path: name, Kind: FolderFile, Size: 1, Digest: [32]byte{1}}
	}
	link := func(name, target string) FolderEntry {
		return FolderEntry{Path: name, Kind: FolderLink, Target: target}
	}
	list := func(entries ...FolderEntry) FolderList {
		slices.SortFunc(entries, func(a, b FolderEntry) int { return strings.Compare(a.Path, b.Path) })
		return entries
	}
	build := FolderEntry{Path: "build", Kind: FolderDirectory}
	for name, c := range map[string]struct {
		list FolderList
		ok   bool
	}{
		"plain":              {list(file("Dockerfile")), true},
		"linked ignore":      {list(file("Dockerfile"), build, file("build/ignore"), link(".dockerignore", "other"), link("other", "build/ignore")), true},
		"linked Dockerfile":  {list(link("Dockerfile", "real"), file("real")), false},
		"absolute ignore":    {list(file("Dockerfile"), link(".dockerignore", "/etc/passwd")), false},
		"parent ignore":      {list(file("Dockerfile"), link(".dockerignore", "../real")), false},
		"through a dir link": {list(file("Dockerfile"), link("up", ".."), link(".dockerignore", "up/real")), false},
		"loop":               {list(file("Dockerfile"), link(".dockerignore", ".dockerignore")), false},
		"missing":            {list(file("other")), false},
	} {
		if _, err := CheckFolderControls(c.list, "Dockerfile"); (err == nil) != c.ok {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestFolderContextTARKeepsLinksAndRefusesDamage(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n", "sub/data": "content"})
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "sub/outside")); err != nil {
		t.Fatal(err)
	}
	f := scan(t, dir)
	s := NewFolderStores()
	base := t.TempDir()
	r, err := s.Receive("root", base, "shop", "shop/web", f.List, folderLimit, folderLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := f.Pieces(r.Needs(), r.Piece); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(); err != nil {
		t.Fatal(err)
	}
	if body, err := r.ReadDockerfile("Dockerfile"); err != nil || string(body) != "FROM scratch\n" {
		t.Fatalf("%q %v", body, err)
	}
	input := FolderInput{Digest: f.List.Digest(), Dockerfile: "Dockerfile"}
	var out bytes.Buffer
	if err := r.WriteContextTAR(context.Background(), input, &out); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for tr := tar.NewReader(&out); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		got[h.Name] = string(body) + h.Linkname
	}
	for name, want := range map[string]string{"context/Dockerfile": "FROM scratch\n", "context/sub/data": "content", "context/sub/outside": "/etc/passwd"} {
		if got[name] != want {
			t.Fatalf("%s is %q", name, got[name])
		}
	}
	data, _ := f.List.Entry("sub/data")
	if err := r.store.root.WriteFile(objectName(data.Digest), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteContextTAR(context.Background(), input, io.Discard); !errors.Is(err, ErrDigest) {
		t.Fatalf("damaged content: %v", err)
	}
	if _, err := r.store.root.Lstat(objectName(data.Digest)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the damaged content is kept: %v", err)
	}
}
