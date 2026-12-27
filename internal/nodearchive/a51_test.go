// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A node that reboots, or a unit someone starts, after a rollback stopped at
// a later step must not leave sfcd running on a moved data directory: stop runs
// every time until start is done.
func TestStopRunsAgainOnASecondRun(t *testing.T) {
	r, dir, eng := rolled(t)
	r.host.failStart = "sfed.service"
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err == nil {
		t.Fatal("the first run did not stop")
	}
	// The node rebooted: sfcd (enabled) is running again on the moved data.
	r.host.active["sfcd.service"] = true
	r.host.failStart = ""
	r.host.calls = nil
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err)
	}
	first := -1
	for i, c := range r.host.calls {
		if c == "stop sfcd.service" {
			first = i
		}
	}
	if first < 0 {
		t.Fatalf("a running sfcd was not stopped again: %v", r.host.calls)
	}
}

// After a finished rollback the archive has step markers; a second roll with
// the same archive would print "already done" for every step and do nothing.
func TestBeginRefusesAnArchiveThatHasBeenRolledBack(t *testing.T) {
	r, dir, eng := rolled(t)
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err)
	}
	if err := Begin(dir); err == nil {
		t.Fatal("an archive with step markers began another roll")
	}
}

// Owners, directory modes, empty directories and the exact file mode come
// back. The file mode must survive a umask: OpenFile's mode is masked and
// ignored for an existing file.
func TestRestoreKeepsOwnersDirectoriesAndModes(t *testing.T) {
	r := newRig(t)
	d := filepath.Join(r.o.DataDir, "cluster-apps", "web", "data")
	if err := os.MkdirAll(filepath.Join(r.o.DataDir, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(d, "db"), "web database")
	os.Chmod(filepath.Join(d, "db"), 0o644)
	os.Chmod(filepath.Join(r.o.DataDir, "empty"), 0o750)
	root := os.Geteuid() == 0
	if root {
		for _, p := range []string{d, filepath.Join(d, "db")} {
			if err := os.Chown(p, 12345, 12346); err != nil {
				t.Skip("chown is not allowed here:", err)
			}
		}
	}
	dir, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if err := Begin(dir); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(r.o.DataDir)
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	eng := &fakeEngine{host: r.host}
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(r.o.DataDir, "empty")); err != nil || st.Mode().Perm() != 0o750 {
		t.Fatalf("empty directory: %v %v", st, err)
	}
	st, err := os.Stat(filepath.Join(d, "db"))
	if err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("file mode: %v %v", st, err)
	}
	if ds, err := os.Stat(d); err != nil || ds.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode: %v %v", ds, err)
	}
	if root {
		for _, p := range []string{d, filepath.Join(d, "db")} {
			s, _ := os.Stat(p)
			if st := s.Sys().(*syscall.Stat_t); st.Uid != 12345 || st.Gid != 12346 {
				t.Fatalf("%s is owned by %d:%d", p, st.Uid, st.Gid)
			}
		}
	}
}

// A cluster app keeps writing below data after sfcd stops: the archive refuses
// naming it, or stops it when told to.
func TestArchiveRefusesARunningClusterAppAndStopsItWhenTold(t *testing.T) {
	r := newRig(t)
	r.host.apps = []string{"sfc-web"}
	if _, err := Archive(r.o); err == nil || !strings.Contains(err.Error(), "sfc-web") {
		t.Fatalf("err=%v", err)
	}
	if _, err := os.Stat(r.o.Root); err == nil {
		t.Fatal("a refused archive left a directory")
	}
	r.o.StopApps = true
	if _, err := Archive(r.o); err != nil || !slices.Contains(r.host.calls, "stop cluster apps") {
		t.Fatalf("err=%v calls=%v", err, r.host.calls)
	}
}

// A file that changed outside the control files is reported as changed, not
// blamed on a cause the check cannot know.
func TestCheckLiveSaysChangedForAFileItCannotExplain(t *testing.T) {
	r := newRig(t)
	dir, _ := Archive(r.o)
	write(t, filepath.Join(r.o.DataDir, "workload", "backups", "b1"), "backup-longer")
	err := CheckLive(dir)
	if err == nil || !strings.Contains(err.Error(), "changed since the archive") || strings.Contains(err.Error(), "old sfcd") {
		t.Fatalf("err=%v", err)
	}
}

// Without a node name the archive refuses, and
// the manifest carries the name the rollback uses.
func TestTheNodeNameIsInTheManifestAndRequired(t *testing.T) {
	r := newRig(t)
	r.o.Node = ""
	if _, err := Archive(r.o); err == nil {
		t.Fatal("an archive without a node name")
	}
	r.o.Node = "jay1"
	dir, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := ReadManifest(dir); err != nil || m.Node != "jay1" {
		t.Fatalf("%+v %v", m, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, manifestName))
	os.Chmod(filepath.Join(dir, manifestName), 0o600)
	os.WriteFile(filepath.Join(dir, manifestName), bytes.Replace(raw, []byte(`"node": "jay1"`), []byte(`"node": ""`), 1), 0o600)
	if _, err := ReadManifest(dir); err == nil {
		t.Fatal("a manifest without a node name was read")
	}
}

// The archive is named after the installed sfcd, not the running binary; the
// newest one is picked by the time it was taken; a partial directory and one
// without a manifest are never picked.
func TestLatestPicksByTimeNotByNameAndTheNameIsTheInstalledVersion(t *testing.T) {
	r := newRig(t)
	r.host.installed = []Package{{"sfcd", "0.1.2.9"}, {"sfcli", "0.1.2.45"}}
	r.host.debs["sfcd.deb"] = Package{"sfcd", "0.1.2.9"}
	r.o.Now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	first, err := Archive(r.o)
	if err != nil || !strings.HasPrefix(filepath.Base(first), "0.1.2.9-") {
		t.Fatalf("%q %v", first, err)
	}
	r.host.installed = []Package{{"sfcd", "0.1.2.56"}, {"sfcli", "0.1.2.45"}}
	r.host.debs["sfcd.deb"] = Package{"sfcd", "0.1.2.56"}
	r.o.Now = func() time.Time { return time.Unix(1_700_000_100, 0) }
	second, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(r.o.Root, "9.9.9-x.partial"), 0o700)
	os.MkdirAll(filepath.Join(r.o.Root, "9.9.9-y"), 0o700)
	got, err := Latest(r.o.Root)
	if err != nil || got != second {
		t.Fatalf("latest = %q, want %q (%v)", got, second, err)
	}
}

// Another filesystem below the data directory (a remote volume, a tmpfs of
// inputs) is not entered: it is listed as left out.
func TestArchiveStaysOnTheDataDirectorysFilesystem(t *testing.T) {
	r := newRig(t)
	mp := filepath.Join(r.o.DataDir, "inputs")
	os.MkdirAll(mp, 0o700)
	if err := syscall.Mount("tmpfs", mp, "tmpfs", 0, ""); err != nil {
		t.Skip("no mount rights here:", err)
	}
	defer syscall.Unmount(mp, 0)
	write(t, filepath.Join(mp, "secret"), "in tmpfs")
	var out bytes.Buffer
	r.o.Out = &out
	dir, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := ReadManifest(dir)
	for _, e := range m.Entries {
		if strings.Contains(e.Path, "inputs") {
			t.Fatalf("entered the mount: %s", e.Path)
		}
	}
	if len(m.Left) != 1 || m.Left[0] != mp || !strings.Contains(out.String(), "left out") {
		t.Fatalf("left=%v out=%s", m.Left, out.String())
	}
}

// A run that stopped between moving data and moving the VPN state finishes the
// second move.
func TestASecondRunMovesTheVPNStateAfterTheDataWasMoved(t *testing.T) {
	r, dir, eng := rolled(t)
	vpn := filepath.Join(r.root, "sfvd")
	write(t, filepath.Join(vpn, "state"), "0.2 vpn")
	aside := r.o.DataDir + ".0.2-earlier"
	write(t, filepath.Join(dir, stateDir, asideName), aside+"\n")
	if err := os.Rename(r.o.DataDir, aside); err != nil {
		t.Fatal(err)
	}
	o := opts(r, dir, eng, &bytes.Buffer{})
	o.VPNDir = vpn
	if err := Rollback(o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(aside + ".vpn/state"); err != nil {
		t.Fatal("the VPN state was not moved aside:", err)
	}
}

// A container that only exists (stopped) below data does not block; one that
// runs does, and an engine that cannot be asked is an error, not "no container".
func TestARunningContainerBlocksAndAnEngineThatIsDownIsNotAnEmptyAnswer(t *testing.T) {
	r, dir, eng := rolled(t)
	r.host.used = []UsedPath{{Name: "web", Paths: []string{filepath.Join(r.o.DataDir, "cluster-apps", "web")}}}
	if err := Rollback(opts(r, dir, eng, &bytes.Buffer{})); err == nil || !strings.Contains(err.Error(), "web") {
		t.Fatalf("err=%v", err)
	}
	r.host.used = nil
	r.host.engineUp = false
	if _, err := r.host.RunningContainersBelow("/x"); err == nil {
		t.Fatal("a down engine answered")
	}
}

// sfcd's tmpfs for secret inputs stays mounted when sfcd stops: the rollback
// unmounts what is left below data, deepest first, naming each.
func TestRollbackUnmountsDeepestFirst(t *testing.T) {
	r, dir, eng := rolled(t)
	inputs := filepath.Join(r.o.DataDir, "workload", "inputs-memory")
	r.host.mounts = []string{filepath.Join(r.o.DataDir, "workload"), inputs, filepath.Join(inputs, "deeper")}
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	var order []string
	for _, c := range r.host.calls {
		if strings.HasPrefix(c, "unmount ") {
			order = append(order, c)
		}
	}
	if !slices.Equal(order, []string{"unmount deeper", "unmount inputs-memory", "unmount workload"}) {
		t.Fatalf("unmount order: %v", order)
	}
}

// A running container that writes below data refuses before anything is unmounted.
func TestARunningContainerRefusesBeforeAnyUnmount(t *testing.T) {
	r, dir, eng := rolled(t)
	r.host.used = []UsedPath{{Name: "web", Paths: []string{filepath.Join(r.o.DataDir, "cluster-apps", "web", "data")}}}
	if err := Rollback(opts(r, dir, eng, &bytes.Buffer{})); err == nil {
		t.Fatal("rolled back under a running container")
	}
	for _, c := range r.host.calls {
		if strings.HasPrefix(c, "unmount ") {
			t.Fatalf("unmounted before the check: %v", r.host.calls)
		}
	}
}

// If the data directory is its own filesystem, renaming it aside would leave an
// empty directory and unmounting "below" it would unmount the data disk: the
// archive refuses at the start, so it is known before the roll, and so does
// the rollback.
func TestADataDirectoryThatIsItsOwnFilesystemRefusesTheArchiveAndTheRollback(t *testing.T) {
	r := newRig(t)
	r.host.dataMount = true
	if _, err := Archive(r.o); err == nil || !strings.Contains(err.Error(), "own filesystem") {
		t.Fatalf("archive: %v", err)
	}
	if _, err := os.Stat(r.o.Root); err == nil {
		t.Fatal("a refused archive left a directory")
	}
	r, dir, eng := rolled(t)
	r.host.dataMount = true
	if err := Rollback(opts(r, dir, eng, &bytes.Buffer{})); err == nil || !strings.Contains(err.Error(), "own filesystem") {
		t.Fatalf("rollback: %v", err)
	}
	if len(r.host.calls) != 0 {
		t.Fatalf("the rollback acted before it refused: %v", r.host.calls)
	}
}
