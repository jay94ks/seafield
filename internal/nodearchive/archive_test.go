// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeHost struct {
	active      map[string]bool
	installed   []Package
	debs        map[string]Package // deb path base -> its package
	free        uint64
	calls       []string
	mounts      []string
	used        []UsedPath
	engine      EngineState
	apps        []string
	sameFS      bool
	failStart   string
	engineUp    bool
	busy        map[string]bool // mounts that cannot be unmounted
	mountPoints []string        // other directories that are their own filesystem
	dataMount   bool            // the data directory is its own filesystem
}

func (f *fakeHost) note(s string) { f.calls = append(f.calls, s) }
func (f *fakeHost) Stop(u string) error {
	f.note("stop " + u)
	f.active[u] = false
	if u == "sfed.service" {
		f.engineUp = false
	}
	return nil
}
func (f *fakeHost) Start(u string) error {
	f.note("start " + u)
	if f.failStart == u {
		return errors.New("boom")
	}
	f.active[u] = true
	if u == "sfed.service" {
		f.engineUp = true
	}
	return nil
}
func (f *fakeHost) Reload() error          { f.note("reload"); return nil }
func (f *fakeHost) Disable(u string) error { f.note("disable " + u); return nil }
func (f *fakeHost) Install(p []string) error {
	f.note("install")
	for _, x := range p {
		f.installed = append(f.installed, Package{Name: "x-" + filepath.Base(x)})
	}
	return nil
}
func (f *fakeHost) Remove(n string) error { f.note("remove " + n); return nil }
func (f *fakeHost) Unmount(p string) error {
	f.note("unmount " + filepath.Base(p))
	if f.busy[p] {
		return errors.New("target is busy")
	}
	f.mounts = slices.DeleteFunc(f.mounts, func(m string) bool { return m == p })
	return nil
}
func (f *fakeHost) IsMountPoint(p string) (bool, error) {
	return f.dataMount || slices.Contains(f.mountPoints, p), nil
}
func (f *fakeHost) MountsBelow(dir string) ([]string, error) {
	var out []string
	for _, m := range f.mounts {
		if strings.HasPrefix(m, dir+"/") {
			out = append(out, m)
		}
	}
	return out, nil
}
func (f *fakeHost) RunningContainersBelow(dir string) ([]UsedPath, error) {
	if !f.engineUp {
		return nil, errors.New("the engine does not answer")
	}
	var out []UsedPath
	for _, u := range f.used {
		var below []string
		for _, p := range u.Paths {
			if strings.HasPrefix(p, dir+"/") {
				below = append(below, p)
			}
		}
		if len(below) > 0 {
			out = append(out, UsedPath{Name: u.Name, Paths: below})
		}
	}
	return out, nil
}
func (f *fakeHost) EngineState() (EngineState, error) {
	return EngineState{Containers: slices.Clone(f.engine.Containers), Networks: slices.Clone(f.engine.Networks), Volumes: slices.Clone(f.engine.Volumes)}, nil
}
func (f *fakeHost) RunningClusterApps() ([]string, error) { return f.apps, nil }
func (f *fakeHost) StopClusterApps() error {
	f.note("stop cluster apps")
	f.apps = nil
	return nil
}
func (f *fakeHost) SameFilesystem(a, b string) (bool, error) { return f.sameFS, nil }
func (f *fakeHost) SocketReady() error                       { f.note("socket"); return nil }

func (f *fakeHost) Active(u string) (bool, error) { return f.active[u], nil }
func (f *fakeHost) Installed() ([]Package, error) { return f.installed, nil }
func (f *fakeHost) DebInfo(p string) (Package, error) {
	if i, ok := f.debs[filepath.Base(p)]; ok {
		return i, nil
	}
	return Package{}, errors.New("not a deb")
}
func (f *fakeHost) Free(string) (uint64, error) { return f.free, nil }

// fakeStops is the engine's record of containers stopped for the cutover and
// the list the old sfcd reads, kept per state directory.
type fakeStops struct {
	recorded  map[string][]string
	damaged   map[string]bool
	written   map[string][]string
	failWrite error
}

func (f *fakeStops) Read(dir string) ([]string, error) {
	if f.damaged[dir] {
		return nil, errors.New("ownership record damaged")
	}
	return slices.Clone(f.recorded[dir]), nil
}

func (f *fakeStops) Write(dir string, ids []string) error {
	if f.failWrite != nil {
		return f.failWrite
	}
	if f.written == nil {
		f.written = map[string][]string{}
	}
	for _, id := range ids {
		if !slices.Contains(f.written[dir], id) {
			f.written[dir] = append(f.written[dir], id)
		}
	}
	return nil
}

type rig struct {
	stops *fakeStops
	t     *testing.T
	root  string
	host  *fakeHost
	o     Options
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newRig(t *testing.T) *rig {
	root := t.TempDir()
	h := &fakeHost{active: map[string]bool{}, free: 1 << 30, sameFS: true,
		installed: []Package{{"sfcd", "0.1.2.45"}, {"sfcli", "0.1.2.45"}, {"other", "1"}},
		debs:      map[string]Package{"sfcd.deb": {"sfcd", "0.1.2.45"}, "sfcli.deb": {"sfcli", "0.1.2.45"}, "old.deb": {"sfcd", "0.1.2.1"}}}
	data := filepath.Join(root, "data")
	write(t, filepath.Join(data, "installation.db"), "install-1")
	write(t, filepath.Join(data, "control", "raft.db"), "raft-1")
	write(t, filepath.Join(data, "control", "fsm.db"), "fsm-1")
	write(t, filepath.Join(data, "workload", "backups", "b1"), "backup")
	write(t, filepath.Join(root, "etc", "node.yaml"), "name: a")
	write(t, filepath.Join(root, "etc", "daemon.json"), "{}")
	write(t, filepath.Join(root, "etc", "sfcd.service"), "[Unit]")
	write(t, filepath.Join(root, "debs", "sfcd.deb"), "deb-sfcd")
	write(t, filepath.Join(root, "debs", "sfcli.deb"), "deb-sfcli")
	write(t, filepath.Join(root, "debs", "old.deb"), "deb-old")
	write(t, filepath.Join(root, "bin", "sfcd"), "binary")
	return &rig{t: t, root: root, host: h, stops: &fakeStops{}, o: Options{
		Host: h, Root: filepath.Join(root, "archive"), NodeYAML: filepath.Join(root, "etc", "node.yaml"), DataDir: data,
		Engine: filepath.Join(root, "etc", "daemon.json"), Units: []string{filepath.Join(root, "etc", "sfcd.service")},
		Self: filepath.Join(root, "bin", "sfcd"), DebDir: filepath.Join(root, "debs"), Packages: []string{"sfcd", "sfcli", "sfc-vpn"},
		Node: "a", Now: func() time.Time { return time.Unix(1_700_000_000, 0) },
	}}
}

func TestArchiveCopiesEverythingAndVerifies(t *testing.T) {
	r := newRig(t)
	dir, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Verify(dir)
	if err != nil || len(m.Debs) != 2 || len(m.Entries) != 7 {
		t.Fatalf("%+v %v", m, err)
	}
	var control int
	for _, e := range m.Entries {
		if e.Control {
			control++
		}
	}
	if control != 3 {
		t.Fatalf("%d control files", control)
	}
	if err := CheckLive(dir); err != nil {
		t.Fatal("an untouched node was refused:", err)
	}
}

func TestArchiveRefusals(t *testing.T) {
	cases := map[string]func(*rig){
		"sfcd running":    func(r *rig) { r.host.active["sfcd.service"] = true },
		"no deb":          func(r *rig) { os.Remove(filepath.Join(r.root, "debs", "sfcli.deb")) },
		"no space":        func(r *rig) { r.host.free = 10 },
		"missing unit":    func(r *rig) { os.Remove(r.o.Units[0]) },
		"symbolic link":   func(r *rig) { os.Symlink("/etc/passwd", filepath.Join(r.o.DataDir, "link")) },
		"wrong deb found": func(r *rig) { r.host.debs["sfcd.deb"] = Package{"sfcd", "0.0.9"} },
	}
	for name, mut := range cases {
		r := newRig(t)
		mut(r)
		if dir, err := Archive(r.o); err == nil || !errors.Is(err, ErrArchive) && name != "symbolic link" {
			t.Errorf("%s: dir=%q err=%v", name, dir, err)
		}
		if _, err := os.Stat(r.o.Root); err == nil {
			t.Errorf("%s: a refused archive left a directory", name)
		}
	}
}

func TestDryRunWritesNothingAndPrintsTheSizes(t *testing.T) {
	r := newRig(t)
	var out bytes.Buffer
	r.o.Dry, r.o.Out = true, &out
	if dir, err := Archive(r.o); err != nil || dir != "" {
		t.Fatal(dir, err)
	}
	if _, err := os.Stat(r.o.Root); err == nil {
		t.Fatal("a dry run wrote")
	}
	if !strings.Contains(out.String(), "workload") || !strings.Contains(out.String(), "control") {
		t.Fatalf("directories missing: %s", out.String())
	}
}

func TestVerifyNamesATamperedFile(t *testing.T) {
	r := newRig(t)
	dir, _ := Archive(r.o)
	p := filepath.Join(dir, filesDir, "data", "control", "raft.db")
	os.Chmod(p, 0o600)
	os.WriteFile(p, []byte("raft-X"), 0o600)
	if _, err := Verify(dir); err == nil || !strings.Contains(err.Error(), "raft.db") {
		t.Fatalf("err=%v", err)
	}
}

// The old sfcd running after the archive is what makes it unusable: a control
// file, any other file, a new file and a gone file each refuse.
func TestCheckLiveRefusesAnOldDaemonThatRanAfterTheArchive(t *testing.T) {
	cases := map[string]func(*rig){
		"control content": func(r *rig) { write(t, filepath.Join(r.o.DataDir, "control", "raft.db"), "raft-2") },
		"other file":      func(r *rig) { write(t, filepath.Join(r.o.DataDir, "workload", "backups", "b1"), "backup-longer") },
		"new file":        func(r *rig) { write(t, filepath.Join(r.o.DataDir, "logs", "x.log"), "x") },
		"gone file":       func(r *rig) { os.Remove(filepath.Join(r.o.DataDir, "workload", "backups", "b1")) },
		"touched": func(r *rig) {
			os.Chtimes(filepath.Join(r.o.DataDir, "workload", "backups", "b1"), time.Now(), time.Now().Add(time.Hour))
		},
	}
	for name, mut := range cases {
		r := newRig(t)
		dir, err := Archive(r.o)
		if err != nil {
			t.Fatal(err)
		}
		mut(r)
		if err := CheckLive(dir); err == nil || !errors.Is(err, ErrArchive) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}
