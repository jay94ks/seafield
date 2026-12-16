// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/reconcile"
	"golang.org/x/sys/unix"
)

// The S1 final native runner must supply a private mount namespace and its own
// freshly created ext4 image/root. This test never formats/mounts user media.
func TestNativeStorageDirectoryIdentityReplacementAndMountLoss(t *testing.T) {
	root, owner, hostNS := os.Getenv("SFC_STORAGE_TEST_ROOT"), os.Getenv("SFC_STORAGE_TEST_OWNER"), os.Getenv("SFC_STORAGE_HOST_MOUNT_NS")
	if root == "" || owner == "" || hostNS == "" {
		t.Skip("requires S1 owned ext4/private mount namespace rollback fixture")
	}
	ns, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil || ns == hostNS || os.Geteuid() != 0 {
		t.Fatal("private privileged test namespace required", err)
	}
	marker, err := os.ReadFile(filepath.Join(root, ".sfc-storage-test-owner"))
	if err != nil || string(marker) != owner {
		t.Fatal("owned test filesystem marker required", err)
	}
	data := filepath.Join(root, "data")
	if err = os.Mkdir(data, 0750); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(data, "original"), []byte("original-data"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(data)
	if err != nil {
		t.Fatal(err)
	}
	r, err := OpenDirectory(root)
	if err != nil {
		t.Fatal("actual stable root identity", err)
	}
	defer r.Close()
	d, err := OpenWithin(r, data)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	saved := d.Identity()
	if saved.UUID != r.Identity().UUID || saved.MountID != r.Identity().MountID {
		t.Fatal("directory/source mount mismatch")
	}
	// Exercise the actual product A2 registration/read-back against this
	// SAME owned filesystem. No fake Directory or independent manager is
	// substituted for native identity, durable pins or same-DB reopen.
	fixture := newRootFixture(t)
	fixture.definition.Path = root
	fixture.book, err = fixture.book.Add(fixture.users, "admin", 0, fixture.definition)
	if err != nil {
		t.Fatal(err)
	}
	declared, _ := fixture.book.Root("node-a", "hdd")
	db := filepath.Join(t.TempDir(), "roots.db")
	m, err := OpenRoots(db, fixture.book.Cluster(), "node-a", fixture.key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	if err = m.Desired(declared); err != nil {
		t.Fatal(err)
	}
	key := RootNativeKey(declared.Reference(fixture.book.Cluster()))
	if _, err = m.Fact(context.Background(), declared); err == nil {
		t.Fatal("desired metadata is not native Ready")
	}
	if err = m.Step(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	fact, err := m.Fact(context.Background(), declared)
	if err != nil || fact.Verify() != nil || !fact.Directory.SameMount(r.Identity()) {
		t.Fatal("actual durable root fact", err)
	}
	fixture.book, err = fixture.book.Observe(fact, fixture.definition.Key)
	if err != nil {
		t.Fatal(err)
	}
	declared, _ = fixture.book.Root("node-a", "hdd")
	if err = m.Desired(declared); err != nil {
		t.Fatal(err)
	}
	beforeSettled, err := m.View(key)
	if err != nil {
		t.Fatal(err)
	}
	if settled, err := m.Settled(context.Background(), declared); err != nil || !settled {
		t.Fatal("actual registered root no-op observation", settled, err)
	}
	afterSettled, err := m.View(key)
	beforeBytes, _ := json.Marshal(beforeSettled)
	afterBytes, _ := json.Marshal(afterSettled)
	if err != nil || !bytes.Equal(beforeBytes, afterBytes) {
		t.Fatal("settled read changed original journal", err)
	}
	space, err := m.Space(context.Background(), declared)
	if err != nil || space.Root != declared.Reference(fixture.book.Cluster()) || space.Total == 0 || space.Available > space.Free || space.Free > space.Total {
		t.Fatal("actual original filesystem space", err)
	}
	pools, err := fixture.book.Capacities([]Space{space})
	if err != nil || len(pools) != 1 || pools[0].Roots != 1 || pools[0].Total != space.Total {
		t.Fatal("actual root space aggregation", err)
	}
	pin, err := m.Pin(context.Background(), declared, "fixed-registration")
	if err != nil || pin.Directory == nil {
		t.Fatal("actual original root pin", err)
	}
	defer pin.Directory.Close()
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	reopenedManager, err := OpenRoots(db, fixture.book.Cluster(), "node-a", fixture.key)
	if err != nil {
		t.Fatal(err)
	}
	m = reopenedManager
	if reopened, err := m.Fact(context.Background(), declared); err != nil || !reopened.Directory.SameMount(fact.Directory) {
		t.Fatal("same DB/native root identity", err)
	}
	if err = os.Symlink(data, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if h, err := OpenWithin(r, filepath.Join(root, "alias")); err == nil {
		_ = h.Close()
		t.Fatal("symlink admitted")
	}
	if h, err := OpenWithin(r, filepath.Join(root, "missing")); err == nil {
		_ = h.Close()
		t.Fatal("missing directory created/adopted")
	}
	after, err := os.Stat(data)
	if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
		t.Fatal("identity query changed original directory", err)
	}
	if err = os.Rename(data, filepath.Join(root, "held-original")); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(data, 0750); err != nil {
		t.Fatal(err)
	}
	replacement, err := OpenWithin(r, data)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Identity().MatchesOriginal(saved) {
		_ = replacement.Close()
		t.Fatal("same pathname replacement adopted original identity")
	}
	_ = replacement.Close()
	raw, err := os.ReadFile(filepath.Join(root, "held-original", "original"))
	if err != nil || string(raw) != "original-data" {
		t.Fatal("original data changed", err)
	}
	if err = unix.Unmount(root, unix.MNT_DETACH); err != nil {
		t.Fatal("owned image detach", err)
	}
	if _, err = m.Fact(context.Background(), declared); err == nil {
		t.Fatal("manager adopted underlying root after mount loss")
	}
	if settled, err := m.Settled(context.Background(), declared); err == nil || settled {
		t.Fatal("settled journal hid original mount loss", settled, err)
	}
	if _, err = m.Space(context.Background(), declared); err == nil {
		t.Fatal("mount loss became zero/underlying space")
	}
	retained, err := m.View(key)
	if err != nil || len(retained.Consumers) != 1 {
		t.Fatal("mount loss erased durable dependency", err)
	}
	fixture.book, err = fixture.book.Drain(fixture.users, "admin", "node-a", "hdd", declared.Revision)
	if err != nil {
		t.Fatal(err)
	}
	declared, _ = fixture.book.Root("node-a", "hdd")
	if err = m.Desired(declared); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), key); !errors.Is(err, reconcile.ErrLease) {
		t.Fatal("root remove passed live pin", err)
	}
	if _, err = m.Closed(declared); err == nil {
		t.Fatal("live root claimed closure")
	}
	if _, err = m.Pin(context.Background(), declared, "late-registration"); err == nil {
		t.Fatal("Drain admitted new root pin")
	}
	if err = pin.Directory.Close(); err != nil {
		t.Fatal(err)
	}
	if err = m.Return(pin); err != nil {
		t.Fatal(err)
	}
	if err = m.Step(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	closed, err := m.Closed(declared)
	if err != nil || closed.Verify() != nil {
		t.Fatal("exact original registration closure", err)
	}
	fixture.book, err = fixture.book.ObserveClosed(closed, fixture.definition.Key)
	if err != nil {
		t.Fatal(err)
	}
	declared, _ = fixture.book.Root("node-a", "hdd")
	if err = m.Desired(declared); err != nil {
		t.Fatal("closure observation rewrote/lost local tombstone", err)
	}
	if _, err = m.Closed(declared); err != nil {
		t.Fatal("same original closure after shared observation", err)
	}
	underlying, err := OpenDirectory(root)
	if err == nil {
		defer underlying.Close()
		if underlying.Identity().MatchesOriginal(r.Identity()) {
			t.Fatal("underlying empty directory adopted as mounted original")
		}
	}
	if !d.Identity().SameData(saved) {
		t.Fatal("original retained FD identity changed")
	}
	fd, err := unix.Openat(d.FD(), "original", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal("original retained inode no longer reads original data", err)
	}
	f := os.NewFile(uintptr(fd), "original-pinned-data")
	raw, err = io.ReadAll(io.LimitReader(f, 64))
	_ = f.Close()
	if err != nil || string(raw) != "original-data" {
		t.Fatal("retained descriptor followed replacement/underlying directory", err)
	}
	t.Log("actual ext4 UUID/export handle; no-follow/preexisting source, replacement refused, retained original data and detached mount not replaced by underlying directory")
}

func TestOpenOrCreateRootCreatesMissingAndCleansUpOnRefusal(t *testing.T) {
	base := t.TempDir()
	p := filepath.Join(base, "a", "b")
	h, created, err := openOrCreateRoot(p)
	if err == nil {
		defer h.Close()
		if !created {
			t.Fatal("missing directory was not reported as created")
		}
	} else if !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	} else if _, e := os.Lstat(filepath.Join(base, "a")); e == nil {
		t.Fatal("refused root left created directories behind")
	}
	if err == nil {
		if _, _, err = openOrCreateRoot(p); err != nil {
			t.Fatal(err)
		}
	}
	// A relative or unclean path never creates anything.
	if _, _, err = openOrCreateRoot("rel/x"); err == nil {
		t.Fatal("relative path accepted")
	}
	// A symlink in place of the root is refused, not replaced.
	l := filepath.Join(base, "link")
	if e := os.Symlink(base, l); e != nil {
		t.Fatal(e)
	}
	if _, created, err = openOrCreateRoot(l); err == nil || created {
		t.Fatal("symlink root accepted")
	}
}

func TestMkdirAllWithin(t *testing.T) {
	dir := t.TempDir()
	r, err := OpenDirectory(dir)
	if err != nil {
		t.Skip("the temp directory is not an openable storage root:", err)
	}
	defer r.Close()
	p := filepath.Join(dir, "tenants", "t", "a", "b")
	made, err := MkdirAllWithin(r, p)
	if err != nil || !made {
		t.Fatal(made, err)
	}
	// The mode is the requested one less the process umask.
	for sub, mode := range map[string]os.FileMode{"tenants": 0o711, "tenants/t": 0o755, "tenants/t/a/b": 0o755} {
		st, err := os.Stat(filepath.Join(dir, sub))
		if err != nil || !st.IsDir() || st.Mode().Perm()&^mode != 0 || st.Mode().Perm()&0o700 != 0o700 {
			t.Fatal(sub, st, err)
		}
	}
	if made, err = MkdirAllWithin(r, p); err != nil || made {
		t.Fatal("second call must create nothing", made, err)
	}
	if _, err = MkdirAllWithin(r, filepath.Join(dir, "..", "x")); err == nil {
		t.Fatal("path outside the root accepted")
	}
	if err = os.Symlink("/tmp", filepath.Join(dir, "tenants", "link")); err != nil {
		t.Fatal(err)
	}
	if _, err = MkdirAllWithin(r, filepath.Join(dir, "tenants", "link", "x")); err == nil {
		t.Fatal("symlink followed")
	}
}

// A root declared as "<disk>:/path" opens through the disk's current mount;
// the handle keeps the declared text and the identity names the real place.
func TestNativeStorageDirectoryThroughADiskName(t *testing.T) {
	root, owner := os.Getenv("SFC_STORAGE_TEST_ROOT"), os.Getenv("SFC_STORAGE_TEST_OWNER")
	if root == "" || owner == "" || os.Geteuid() != 0 {
		t.Skip("requires S1 owned ext4/private mount namespace rollback fixture")
	}
	data := filepath.Join(root, "named")
	if err := os.MkdirAll(filepath.Join(data, "sub"), 0750); err != nil {
		t.Fatal(err)
	}
	SetDiskLookup(func(name string) (string, bool) { return root, name == "fixture" })
	t.Cleanup(func() { SetDiskLookup(nil) })
	byName, err := OpenDirectory("fixture:/named")
	if err != nil {
		t.Fatal(err)
	}
	defer byName.Close()
	direct, err := OpenDirectory(data)
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	if !byName.Identity().SameData(direct.Identity()) {
		t.Fatal("the same directory must have the same identity by name and by path")
	}
	sub, err := OpenWithin(byName, "fixture:/named/sub")
	if err != nil {
		t.Fatal(err)
	}
	sub.Close()
	SetDiskLookup(func(string) (string, bool) { return "", false })
	if _, err = OpenDirectory("fixture:/named"); !errors.Is(err, ErrDiskMissing) {
		t.Fatal("a disk that is not mounted must be missing", err)
	}
}
