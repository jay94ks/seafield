// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

const folderLimit = 64 << 20

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func scan(t *testing.T, dir string) *Folder {
	t.Helper()
	f, err := ScanFolder(context.Background(), dir, "Dockerfile", folderLimit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func paths(l FolderList) []string {
	var out []string
	for _, e := range l {
		out = append(out, e.Path)
	}
	return out
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{1}).Read(b)
	return string(b)
}

// send runs one transfer and returns how many content bytes were asked for.
func send(t *testing.T, store *FolderStore, f *Folder) (int64, *FolderReceive) {
	t.Helper()
	r, err := store.Receive(f.List, folderLimit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	var asked int64
	for _, n := range r.Needs() {
		asked += n.Size - n.Offset
	}
	if err := f.Pieces(r.Needs(), r.Piece); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(); err != nil {
		t.Fatal(err)
	}
	return asked, r
}

func openStore(t *testing.T) *FolderStore {
	t.Helper()
	s, err := OpenFolderStore(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestFolderScanAppliesDockerignore(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"Dockerfile": "FROM scratch\n", ".dockerignore": "node_modules\n*.log\nDockerfile\nbuild\n!build/keep/a\n",
		"main.go": "x", "node_modules/a/b": "y", "out.log": "z", "build/drop": "d", "build/keep/a": "a",
	})
	got := paths(scan(t, dir).List)
	want := []string{".dockerignore", "Dockerfile", "build", "build/keep", "build/keep/a", "main.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
}

func TestFolderScanNeverFollowsLinks(t *testing.T) {
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"secret": "s"})
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n"})
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	f := scan(t, dir)
	if got := paths(f.List); !slices.Equal(got, []string{"Dockerfile", "out"}) {
		t.Fatalf("listed %v", got)
	}
	store := openStore(t)
	_, r := send(t, store, f)
	built := t.TempDir()
	if err := r.Materialize(built); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(built, "out")); err != nil || target != outside {
		t.Fatalf("link %q %v", target, err)
	}
}

func TestFolderScanRefusals(t *testing.T) {
	dir := t.TempDir()
	if _, err := ScanFolder(context.Background(), dir, "Dockerfile", folderLimit); err == nil {
		t.Fatal("a folder without a Dockerfile was accepted")
	}
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n", "big": random(4096)})
	if _, err := ScanFolder(context.Background(), dir, "Dockerfile", 1024); err == nil {
		t.Fatal("a folder over the limit was accepted")
	}
	if _, err := ScanFolder(context.Background(), dir, "../Dockerfile", folderLimit); err == nil {
		t.Fatal("a Dockerfile outside the folder was accepted")
	}
}

func TestFolderSendsOnlyWhatIsMissing(t *testing.T) {
	dir := t.TempDir()
	big := random(3*FolderPieceBytes + 17)
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n", "big": big, "copy": big, "empty": "", "sub/run.sh": "#!/bin/sh\n"})
	if err := os.Chmod(filepath.Join(dir, "sub/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := openStore(t)
	asked, r := send(t, store, scan(t, dir))
	if asked != int64(len(big)+len("FROM scratch\n")+len("#!/bin/sh\n")) {
		t.Fatalf("first send asked for %d bytes", asked)
	}
	built := t.TempDir()
	if err := r.Materialize(built); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"big": big, "copy": big, "empty": "", "sub/run.sh": "#!/bin/sh\n"} {
		if got, err := os.ReadFile(filepath.Join(built, name)); err != nil || string(got) != want {
			t.Fatalf("%s differs: %v", name, err)
		}
	}
	if info, err := os.Stat(filepath.Join(built, "sub/run.sh")); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("run.sh mode: %v", err)
	}

	writeTree(t, dir, map[string]string{"sub/run.sh": "#!/bin/sh\necho\n"})
	if asked, _ = send(t, store, scan(t, dir)); asked != int64(len("#!/bin/sh\necho\n")) {
		t.Fatalf("second send asked for %d bytes", asked)
	}
	// The content the folder no longer uses is gone.
	old := sha256.Sum256([]byte("#!/bin/sh\n"))
	if _, err := store.root.Lstat(objectName(old)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old content is still kept: %v", err)
	}
}

func TestFolderResumesAfterTheLastPiece(t *testing.T) {
	dir := t.TempDir()
	big := random(5 * FolderPieceBytes)
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n", "big": big})
	f := scan(t, dir)
	store := openStore(t)
	first, err := store.Receive(f.List, folderLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	stop := errors.New("connection lost")
	sent := 0
	err = f.Pieces(first.Needs(), func(p []byte) error {
		if sent == 2 {
			return stop
		}
		sent++
		return first.Piece(p)
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if first.Commit() == nil {
		t.Fatal("an unfinished transfer was committed")
	}
	asked, r := send(t, store, f)
	total := int64(len(big) + len("FROM scratch\n"))
	if asked != total-2*FolderPieceBytes {
		t.Fatalf("resume asked for %d of %d bytes", asked, total)
	}
	built := t.TempDir()
	if err := r.Materialize(built); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(built, "big")); err != nil || string(got) != big {
		t.Fatalf("resumed content differs: %v", err)
	}
}

func TestFolderRefusesWrongContent(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n"})
	f := scan(t, dir)
	store := openStore(t)
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	r, err := store.Receive(f.List, folderLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Piece(encoder.EncodeAll([]byte("FROM scratc!\n"), nil)); !errors.Is(err, ErrDigest) {
		t.Fatalf("wrong bytes: %v", err)
	}
	for name, piece := range map[string][]byte{
		"short":    encoder.EncodeAll([]byte("FROM"), nil),
		"long":     encoder.EncodeAll([]byte("FROM scratch\nmore"), nil),
		"expands":  encoder.EncodeAll(make([]byte, 8*FolderPieceBytes), nil),
		"not zstd": []byte("FROM scratch\n"),
	} {
		r, err := store.Receive(f.List, folderLimit)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Piece(piece); err == nil {
			t.Fatalf("%s piece was accepted", name)
		}
		r.Close()
	}
}

func TestFolderListRefusesPathsOutside(t *testing.T) {
	file := func(name string) FolderEntry {
		return FolderEntry{Path: name, Kind: FolderFile, Digest: sha256.Sum256(nil)}
	}
	for name, list := range map[string]FolderList{
		"parent":         {file("../a")},
		"absolute":       {file("/a")},
		"unclean":        {file("a/../b")},
		"no directory":   {file("a/b")},
		"through a link": {{Path: "a", Kind: FolderLink, Target: "/etc"}, file("a/passwd")},
		"unsorted":       {file("b"), file("a")},
		"twice":          {file("a"), file("a")},
		"empty":          {},
	} {
		if _, err := list.Check(folderLimit); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// A content one tenant sent is asked for again from every other tenant and
// repository: the answer never tells that someone else holds it.
func TestFolderStoreIsPerTenantAndRepository(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n", "shared": random(4096)})
	f := scan(t, dir)
	base := t.TempDir()
	open := func(tenant, repository string) *FolderStore {
		at, err := FolderStoreDir(base, tenant, repository)
		if err != nil {
			t.Fatal(err)
		}
		s, err := OpenFolderStore(at)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	total := int64(4096 + len("FROM scratch\n"))
	if asked, _ := send(t, open("one", "shop/web"), f); asked != total {
		t.Fatalf("asked for %d", asked)
	}
	for _, other := range [][2]string{{"two", "shop/web"}, {"one", "shop/api"}} {
		if asked, _ := send(t, open(other[0], other[1]), f); asked != total {
			t.Fatalf("%v was told some content is held: asked for %d of %d", other, asked, total)
		}
	}
	if asked, _ := send(t, open("one", "shop/web"), f); asked != 0 {
		t.Fatalf("the same tenant and repository were asked again for %d", asked)
	}
	for _, tenant := range []string{"", "..", "a/b"} {
		if _, err := FolderStoreDir(base, tenant, "shop/web"); err == nil {
			t.Fatalf("tenant %q was accepted", tenant)
		}
	}
}

func TestFolderFileChangedWhileSent(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n", "a": "first"})
	f := scan(t, dir)
	writeTree(t, dir, map[string]string{"a": "other"})
	r, err := openStore(t).Receive(f.List, folderLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := f.Pieces(r.Needs(), r.Piece); err == nil || !strings.Contains(err.Error(), "a changed") {
		t.Fatalf("a changed file was sent: %v", err)
	}
}

func TestFolderManySmallFiles(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"Dockerfile": "FROM scratch\n"}
	for i := range 20_000 {
		files[fmt.Sprintf("src/%03d/%d", i%100, i)] = fmt.Sprint(i)
	}
	writeTree(t, dir, files)
	store := openStore(t)
	started := time.Now()
	_, r := send(t, store, scan(t, dir))
	if err := r.Materialize(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Logf("20000 files sent and written in %s", time.Since(started))
}

func TestFolderDamagedContentIsFetchedAgain(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n", "a": "intact"})
	f := scan(t, dir)
	store := openStore(t)
	send(t, store, f)
	// Same size, other bytes.
	if err := store.root.WriteFile(objectName(sha256.Sum256([]byte("intact"))), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked, r := send(t, store, f)
	if asked != 0 {
		t.Fatalf("asked for %d", asked)
	}
	if err := r.Materialize(t.TempDir()); !errors.Is(err, ErrDigest) {
		t.Fatalf("damaged content was written: %v", err)
	}
	if asked, r = send(t, store, f); asked != int64(len("intact")) {
		t.Fatalf("asked for %d after the damage", asked)
	}
	if err := r.Materialize(t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

// Sends that are never committed do not pile up in the store.
func TestFolderUncommittedSendsDoNotAccumulate(t *testing.T) {
	store := openStore(t)
	count := func() (n int) {
		for _, sub := range []string{"objects", "partial"} {
			entries, err := fs.ReadDir(store.root.FS(), sub)
			if err != nil {
				t.Fatal(err)
			}
			n += len(entries)
		}
		return n
	}
	for i := range 3 {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n", "a": fmt.Sprint("version ", i)})
		f := scan(t, dir)
		r, err := store.Receive(f.List, folderLimit)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Pieces(r.Needs(), r.Piece); err != nil {
			t.Fatal(err)
		}
		r.Close()
		if got := count(); got != 2 {
			t.Fatalf("send %d left %d contents", i, got)
		}
	}
}

func TestFolderDockerfileIgnoreComesFirst(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"web.Dockerfile": "FROM scratch\n", "web.Dockerfile.dockerignore": "b\n", ".dockerignore": "a\n", "a": "1", "b": "2"})
	f, err := ScanFolder(context.Background(), dir, "web.Dockerfile", folderLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := []string{".dockerignore", "a", "web.Dockerfile", "web.Dockerfile.dockerignore"}
	if got := paths(f.List); !slices.Equal(got, want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
}

func TestFolderRefusesLinkTargetNotUTF8(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"Dockerfile": "FROM scratch\n"})
	if err := os.Symlink("a\xffb", filepath.Join(dir, "l")); err != nil {
		t.Fatal(err)
	}
	if _, err := ScanFolder(context.Background(), dir, "Dockerfile", folderLimit); err == nil || !strings.Contains(err.Error(), "UTF-8") {
		t.Fatalf("accepted: %v", err)
	}
	list := FolderList{{Path: "l", Kind: FolderLink, Target: "a\xffb"}}
	if _, err := list.Check(folderLimit); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
