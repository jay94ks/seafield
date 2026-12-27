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

// fakeEngine is the engine behind the fake host: the live state is the host's.
type fakeEngine struct {
	host        *fakeHost
	attachedNet map[string]bool // network IDs that still have a container attached
}

func (e *fakeEngine) State() (EngineState, error) { return e.host.EngineState() }
func (e *fakeEngine) RemoveContainer(id string) error {
	for i, c := range e.host.engine.Containers {
		if c.ID == id {
			e.host.note("rm container " + c.Name)
			e.host.engine.Containers = slices.Delete(e.host.engine.Containers, i, i+1)
			return nil
		}
	}
	return errors.New("no such container")
}
func (e *fakeEngine) RemoveNetwork(id string) error {
	if e.attachedNet[id] {
		return errors.New("network has active endpoints")
	}
	for i, n := range e.host.engine.Networks {
		if n.ID == id {
			e.host.note("rm network " + n.Name)
			e.host.engine.Networks = slices.Delete(e.host.engine.Networks, i, i+1)
			return nil
		}
	}
	return errors.New("no such network")
}

const taken = 1_700_000_000 // the rig's archive time

// rolled is a node that was archived, began the roll and then ran 0.2: its data
// directory holds 0.2 state and the engine holds what 0.2 made.
func rolled(t *testing.T) (*rig, string, *fakeEngine) {
	r := newRig(t)
	// The engine at archive time: three old containers ran, and an old network.
	r.host.engine = EngineState{
		Containers: []EngineContainer{
			{ID: "c1", Name: "old-web", Owned: true, Running: true, Created: taken - 100, Key: "workload/task/shop/web/web"},
			{ID: "c2", Name: "old-secret", Owned: true, Running: true, Created: taken - 100, Key: "workload/task/shop/db/db"},
			{ID: "c3", Name: "old-gone", Owned: true, Running: true, Created: taken - 100, Key: "workload/task/shop/api/api"},
		},
		Volumes:  []EngineVolume{{ID: "v1", Name: "v1", Owned: true, Key: "workload/volume/shop/db/data"}},
		Networks: []EngineNetwork{{ID: "n1", Name: "old-net", Owned: true, Created: taken - 100}},
	}
	dir, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if err := Begin(dir); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(r.o.DataDir)
	write(t, filepath.Join(r.o.DataDir, "control", "raft.db"), "0.2 raft")
	write(t, filepath.Join(r.root, "etc", "node.yaml"), "name: a\n0.2: true")
	r.host.calls = nil
	// A running 0.2 node: its three daemons are up.
	r.host.active = map[string]bool{"sfvd.service": true, "sfcd.service": true, "sfed.service": true}
	r.host.engineUp = true
	// sfcd's tmpfs for secret inputs is mounted below data and nothing unmounts it.
	inputs := filepath.Join(r.o.DataDir, "workload", "inputs-memory")
	r.host.mounts = []string{inputs}
	// What 0.2 did: old-secret ended, old-gone was removed, new things were made.
	r.host.engine = EngineState{
		Containers: []EngineContainer{
			{ID: "c1", Name: "old-web", Owned: true, Running: true, Created: taken - 100},
			{ID: "c2", Name: "old-secret", Owned: true, Running: false, Created: taken - 100},
			{ID: "c4", Name: "new-web", Owned: true, Running: true, Created: taken + 100},
			{ID: "c5", Name: "someone-elses", Owned: false, Running: true, Created: taken + 100},
			{ID: "c6", Name: "unknown-old", Owned: true, Running: true, Created: taken - 50},
		},
		Networks: []EngineNetwork{
			{ID: "n1", Name: "old-net", Owned: true, Created: taken - 100},
			{ID: "n2", Name: "new-net", Owned: true, Created: taken + 100},
			{ID: "n3", Name: "new-net-attached", Owned: true, Created: taken + 100},
		},
	}
	// Old containers that still run keep their secret inputs; they do not block.
	r.host.used = []UsedPath{{Name: "old-web", Paths: []string{filepath.Join(inputs, "ab12", "db-password")}}}
	return r, dir, &fakeEngine{host: r.host, attachedNet: map[string]bool{"n3": true}}
}

func opts(r *rig, dir string, eng *fakeEngine, out *bytes.Buffer) RollbackOptions {
	return RollbackOptions{Host: r.host, Engine: eng, Stops: r.stops, Dir: dir, Sleep: func(time.Duration) {}, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }, Out: out}
}

func TestRollbackRestoresInOrderAndKeepsThe02State(t *testing.T) {
	r, dir, eng := rolled(t)
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	want := []string{"stop sfvd.service", "stop sfcd.service", "start sfed.service", "rm container new-web", "rm network new-net", "stop cluster apps",
		"unmount inputs-memory", "stop sfed.service", "install", "reload", "start sfed.service", "start sfcd.service", "socket"}
	if got := r.host.calls; !slices.Equal(got, want) {
		t.Fatalf("calls:\n got %v\nwant %v", got, want)
	}
	if raw, _ := os.ReadFile(filepath.Join(r.o.DataDir, "control", "raft.db")); string(raw) != "raft-1" {
		t.Fatalf("raft.db = %q", raw)
	}
	if raw, _ := os.ReadFile(r.o.NodeYAML); string(raw) != "name: a" {
		t.Fatalf("node.yaml = %q", raw)
	}
	asides, _ := filepath.Glob(r.o.DataDir + ".0.2-*")
	if len(asides) != 1 {
		t.Fatalf("aside: %v", asides)
	}
	if raw, _ := os.ReadFile(filepath.Join(asides[0], "control", "raft.db")); string(raw) != "0.2 raft" {
		t.Fatal("the 0.2 state was not kept")
	}
	// Compared by ID: what is not 0.2's stays, and what cannot be said is named.
	left := map[string]bool{}
	for _, c := range r.host.engine.Containers {
		left[c.Name] = true
	}
	if !left["someone-elses"] || !left["unknown-old"] || !left["old-web"] || !left["old-secret"] || left["new-web"] {
		t.Fatalf("containers left: %v", left)
	}
	for _, want := range []string{"old container old-gone is gone", "old container old-secret ran when the archive was taken and has ended: not started", "unknown-old", "network new-net-attached left: network has active endpoints"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if slices.Contains(r.host.calls, "start container old-secret") {
		t.Fatal("a container that ended was started again")
	}
	if err := CheckLive(dir); err != nil {
		t.Fatal(err)
	}
}

// 0.2's web has the name of the old one: only the ID tells them apart.
func TestAContainerWithAnOldNameButANewIDIsRemoved(t *testing.T) {
	r, dir, eng := rolled(t)
	r.host.engine.Containers = append(r.host.engine.Containers, EngineContainer{ID: "c9", Name: "old-web", Owned: true, Running: true, Created: taken + 200})
	if err := Rollback(opts(r, dir, eng, &bytes.Buffer{})); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.host.engine.Containers {
		if c.ID == "c9" {
			t.Fatal("0.2's container with the old name stayed")
		}
		if c.ID == "c1" && c.Name != "old-web" {
			t.Fatal("the old container was touched")
		}
	}
	if !slices.Contains(r.host.calls, "rm container old-web") {
		t.Fatalf("calls %v", r.host.calls)
	}
}

func TestRollbackTwiceChangesNothingTheSecondTime(t *testing.T) {
	r, dir, eng := rolled(t)
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err)
	}
	r.host.calls = nil
	out.Reset()
	if err := Rollback(opts(r, dir, eng, &out)); err != nil || len(r.host.calls) != 0 || strings.Count(out.String(), "already done") != 9 {
		t.Fatalf("calls=%v err=%v out=%s", r.host.calls, err, out.String())
	}
}

func TestRollbackStopsAtAFailedStepAndResumesThere(t *testing.T) {
	r, dir, eng := rolled(t)
	r.host.failStart = "sfcd.service"
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err == nil || !strings.Contains(err.Error(), "sfcd cannot be started") {
		t.Fatal(err)
	}
	r.host.failStart = ""
	r.host.calls = nil
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(r.host.calls, "install") || slices.Contains(r.host.calls, "stop cluster apps") || slices.Contains(r.host.calls, "stop sfed.service") {
		t.Fatalf("finished steps ran again: %v", r.host.calls)
	}
	if !slices.Contains(r.host.calls, "start sfcd.service") {
		t.Fatalf("the stopped step did not run again: %v", r.host.calls)
	}
}

func TestRollbackRefusals(t *testing.T) {
	cases := map[string]func(*rig, string){
		"tampered archive": func(r *rig, dir string) {
			p := filepath.Join(dir, filesDir, "data", "installation.db")
			os.Chmod(p, 0o600)
			os.WriteFile(p, []byte("x"), 0o600)
		},
		"busy mount below data": func(r *rig, dir string) {
			m := filepath.Join(r.o.DataDir, "workload", "inputs-memory")
			r.host.busy = map[string]bool{m: true}
		},
		"container writing below data": func(r *rig, dir string) {
			r.host.used = append(r.host.used, UsedPath{Name: "db", Paths: []string{filepath.Join(r.o.DataDir, "cluster-apps", "web", "data")}})
		},
		"another filesystem": func(r *rig, dir string) { r.host.sameFS = false },
		"engine down":        func(r *rig, dir string) { r.host.failStart = "sfed.service" },
	}
	for name, mut := range cases {
		r, dir, eng := rolled(t)
		mut(r, dir)
		var out bytes.Buffer
		if err := Rollback(opts(r, dir, eng, &out)); err == nil || !errors.Is(err, ErrArchive) {
			t.Errorf("%s: err=%v", name, err)
		}
		if _, err := os.Stat(filepath.Join(r.o.DataDir, "control", "raft.db")); err != nil {
			t.Errorf("%s: the data directory was touched", name)
		}
	}
}

// The old sfcd ran after the archive and the roll never began: rollback
// refuses; with nothing changed it says there is nothing to do.
func TestRollbackBeforeTheRollBegan(t *testing.T) {
	r := newRig(t)
	dir, _ := Archive(r.o)
	eng := &fakeEngine{host: r.host}
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil || !strings.Contains(out.String(), "nothing to do") || len(r.host.calls) != 0 {
		t.Fatalf("err=%v out=%s calls=%v", err, out.String(), r.host.calls)
	}
	write(t, filepath.Join(r.o.DataDir, "control", "raft.db"), "raft-2")
	if err := Rollback(opts(r, dir, eng, &out)); err == nil {
		t.Fatal("a stale archive was rolled back to")
	}
	if err := Begin(dir); err == nil {
		t.Fatal("the roll began on a stale archive")
	}
}

func TestDryRunOfRollbackNamesTheMountsItWillUnmount(t *testing.T) {
	r, dir, eng := rolled(t)
	r.host.mounts = []string{filepath.Join(r.o.DataDir, "m")}
	var out bytes.Buffer
	o := opts(r, dir, eng, &out)
	o.Dry = true
	if err := Rollback(o); err != nil || !strings.Contains(out.String(), "unmount") || len(r.host.calls) != 0 {
		t.Fatalf("%v %s", err, out.String())
	}
}

// The engine at archive time is part of the manifest.
func TestTheEngineStateIsInTheManifest(t *testing.T) {
	r, dir, _ := rolled(t)
	m, err := ReadManifest(dir)
	if err != nil || len(m.Engine.Containers) != 3 || len(m.Engine.Networks) != 1 || m.Engine.Containers[0].ID != "c1" {
		t.Fatalf("%+v %v", m.Engine, err)
	}
	_ = r
}

// Only paths below data count: old containers that keep their secret inputs
// do not block; one with the secret socket directory is named; any other path blocks.
func TestClassify(t *testing.T) {
	data := "/d"
	in := data + "/" + InputsMemoryDir
	var out bytes.Buffer
	got := classify(data, []UsedPath{
		{Name: "a", Paths: []string{in + "/x/y"}},
		{Name: "b", Paths: []string{in + "/sfev/b"}},
		{Name: "c", Paths: []string{data + "/cluster-apps/web"}},
		{Name: "d", Paths: []string{in + "/x", data + "/volumes/v"}},
	}, &out)
	if !slices.Equal(got, []string{"c", "d"}) || !strings.Contains(out.String(), "container b loses its secret socket") || strings.Contains(out.String(), "container a") {
		t.Fatalf("%v %s", got, out.String())
	}
}

// Anything old and unknown, or made before the archive, is not removed.
func TestPlanEngineRemovesOnlyWhatIsOwnedNewAndNotInTheSnapshot(t *testing.T) {
	snap := EngineState{Containers: []EngineContainer{{ID: "a", Name: "a", Owned: true, Created: 1}}}
	live := EngineState{Containers: []EngineContainer{
		{ID: "a", Name: "a", Owned: true, Created: 1},
		{ID: "n", Name: "n", Owned: true, Created: 50},
		{ID: "f", Name: "f", Owned: false, Created: 50},
		{ID: "o", Name: "o", Owned: true, Created: 5},
	}}
	p := planEngine(snap, live, 10)
	if len(p.removeContainers) != 1 || p.removeContainers[0].ID != "n" || len(p.notes) != 1 {
		t.Fatalf("%+v", p)
	}
}

// The rollback ends with the apps that ran when the archive was taken and do
// not run now, compared by ID: an app with a volume first, then by name; an
// app whose container still runs, or whose name a 0.2 container took, is not
// listed.
func TestRollbackEndsWithTheAppsToDeploy(t *testing.T) {
	r, dir, eng := rolled(t)
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err)
	}
	want := "redeploy: 2 app(s) ran on this node and do not run now; deploy them again, apps with a volume first:\n  shop/db (has a volume): old-secret\n  shop/api: old-gone\n"
	if !strings.Contains(out.String(), want) {
		t.Fatalf("output:\n%s", out.String())
	}
	if strings.Contains(out.String(), "shop/web") || !strings.Contains(out.String(), "took 0s from its first stop") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestRedeployListCompareByIDAndEmptyWhenAllRun(t *testing.T) {
	snap := EngineState{Containers: []EngineContainer{{ID: "a", Name: "web", Running: true, Key: "workload/task/t/x/web"}, {ID: "b", Name: "other", Running: true, Key: "bridge/not-an-app"}}}
	live := EngineState{Containers: []EngineContainer{{ID: "z", Name: "web", Running: true, Key: "workload/task/t/x/web"}}}
	if got := redeployList(snap, live); len(got) != 1 || got[0].String() != "t/x" {
		t.Fatalf("a new container with the old name hides the old one: %v", got)
	}
	live.Containers = append(live.Containers, EngineContainer{ID: "a", Running: true})
	if got := redeployList(snap, live); len(got) != 0 {
		t.Fatalf("%v", got)
	}
	var out bytes.Buffer
	printRedeploy(&out, nil)
	if !strings.Contains(out.String(), "every app container of the archive runs again") {
		t.Fatal(out.String())
	}
}

// sfcd restarts the containers the engine marked as stopped soon after it is
// up; the list is read again while it is not empty and what returned is gone
// from it. What stays is printed with the line that tells to check first.
func TestTheAppListIsReadAgainWhileSfcdBringsContainersBack(t *testing.T) {
	r, dir, eng := rolled(t)
	reads, slept := 0, 0
	back := &returning{fakeEngine: eng, after: 2, bring: func() {
		for i := range r.host.engine.Containers {
			if r.host.engine.Containers[i].ID == "c2" {
				r.host.engine.Containers[i].Running = true
			}
		}
	}, reads: &reads}
	var out bytes.Buffer
	o := opts(r, dir, nil, &out)
	o.Engine = back
	o.Sleep = func(time.Duration) { slept++ }
	if err := Rollback(o); err != nil {
		t.Fatal(err)
	}
	if slept == 0 || slept > 12 || strings.Contains(out.String(), "shop/db") || !strings.Contains(out.String(), "shop/api: old-gone") || !strings.Contains(out.String(), "sfcli app list") {
		t.Fatalf("slept=%d out:\n%s", slept, out.String())
	}
}

// A resumed rollback reports the whole time from the first stop.
func TestAResumedRollbackReportsTheTimeFromTheFirstStop(t *testing.T) {
	r, dir, eng := rolled(t)
	r.host.failStart = "sfcd.service"
	clock := time.Unix(1_800_000_000, 0)
	o := opts(r, dir, eng, &bytes.Buffer{})
	o.Now = func() time.Time { return clock }
	if err := Rollback(o); err == nil {
		t.Fatal("expected the failed start")
	}
	r.host.failStart = ""
	clock = clock.Add(90 * time.Second)
	var out bytes.Buffer
	o.Out = &out
	if err := Rollback(o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "this run took 0s") || !strings.Contains(out.String(), "it took 1m30s") {
		t.Fatal(out.String())
	}
}

// returning is an engine whose old container comes back after some reads.
type returning struct {
	*fakeEngine
	after int
	bring func()
	reads *int
}

func (e *returning) State() (EngineState, error) {
	*e.reads++
	if *e.reads == e.after {
		e.bring()
	}
	return e.fakeEngine.State()
}

// The first-stop marker only informs: when it cannot be written the rollback
// names the reason and goes on.
func TestARollbackGoesOnWhenTheFirstStopMarkerCannotBeWritten(t *testing.T) {
	r, dir, eng := rolled(t)
	// A link to a missing directory: it cannot be read and cannot be created.
	if err := os.Symlink(filepath.Join(dir, "missing", "x"), filepath.Join(dir, stateDir, firstStopMarker)); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	if !strings.Contains(out.String(), "the first-stop time could not be recorded") || !strings.Contains(out.String(), "rollback finished") {
		t.Fatal(out.String())
	}
}

// standbyRig gives the rig a standby sfcd: its own unit file, node file and data.
func standbyRig(t *testing.T, r *rig) *StandbyHome {
	t.Helper()
	h := &StandbyHome{
		Unit:     "sfcd-new.service",
		UnitFile: filepath.Join(r.root, "systemd", "sfcd-new.service"),
		NodeYAML: filepath.Join(r.root, "etc", "new.yaml"),
		DataDir:  filepath.Join(r.root, "new-data"),
	}
	write(t, h.UnitFile, "[Unit]")
	write(t, h.NodeYAML, "standby: true")
	write(t, filepath.Join(h.DataDir, "control", "raft.db"), "standby raft")
	return h
}

func TestRollbackTakesTheStandbyHomeAwayAndKeepsIt(t *testing.T) {
	r := newRig(t)
	r.o.Standby = standbyRig(t, r)
	dir, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := Verify(dir); err != nil || m.Standby == nil || m.Standby.Unit != "sfcd-new.service" {
		t.Fatalf("manifest: %+v %v", m.Standby, err)
	}
	if err := Begin(dir); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(r.o.DataDir)
	write(t, filepath.Join(r.o.DataDir, "control", "raft.db"), "0.2 raft")
	r.host.calls = nil
	r.host.active = map[string]bool{"sfvd.service": true, "sfcd.service": true, "sfed.service": true, "sfcd-new.service": true}
	r.host.engineUp = true
	eng := &fakeEngine{host: r.host}
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	if r.host.active["sfcd-new.service"] {
		t.Fatal("the standby unit still runs")
	}
	if !slices.Contains(r.host.calls, "disable sfcd-new.service") {
		t.Fatalf("calls: %v", r.host.calls)
	}
	if slices.Index(r.host.calls, "stop sfcd-new.service") > slices.Index(r.host.calls, "disable sfcd-new.service") {
		t.Fatal("the unit was disabled before it was stopped")
	}
	h := r.o.Standby
	for _, p := range []string{h.UnitFile, h.NodeYAML, h.DataDir} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s is still in place", p)
		}
	}
	// Each is renamed where it is: /etc and the data directory need not share a filesystem.
	for _, p := range []string{h.UnitFile, h.NodeYAML, h.DataDir} {
		g, _ := filepath.Glob(p + ".0.2-*.aside")
		if len(g) != 1 {
			t.Fatalf("aside of %s: %v", p, g)
		}
	}
	g, _ := filepath.Glob(h.DataDir + ".0.2-*.aside")
	if raw, _ := os.ReadFile(filepath.Join(g[0], "control", "raft.db")); string(raw) != "standby raft" {
		t.Fatal("the standby state was not kept")
	}
	// A second run finds them moved and says nothing is missing.
	out.Reset()
	r.host.calls = nil
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	if strings.Contains(out.String(), "was not there") {
		t.Fatalf("a path moved by the first run was reported as missing:\n%s", out.String())
	}
}

func TestArchiveRefusesAStandbyWhosePathsAreNotThereBeforeTouchingAnything(t *testing.T) {
	for name, gone := range map[string]func(h *StandbyHome) string{
		"unit file": func(h *StandbyHome) string { return h.UnitFile },
		"node file": func(h *StandbyHome) string { return h.NodeYAML },
		"data":      func(h *StandbyHome) string { return h.DataDir },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			h := standbyRig(t, r)
			os.RemoveAll(gone(h))
			r.o.Standby = h
			r.host.apps = []string{"cluster-web"}
			r.o.StopApps = true
			if _, err := Archive(r.o); err == nil || !strings.Contains(err.Error(), gone(h)) {
				t.Fatalf("err = %v", err)
			}
			if slices.Contains(r.host.calls, "stop cluster apps") {
				t.Fatal("the cluster apps were stopped before the standby was checked")
			}
			if g, _ := filepath.Glob(r.o.Root + "/*"); len(g) != 0 {
				t.Fatalf("left behind: %v", g)
			}
			r.o.Dry = true
			if _, err := Archive(r.o); err == nil {
				t.Fatal("--dry-run did not check the standby")
			}
		})
	}
}

func TestArchiveRefusesAStandbyDataDirectoryThatIsItsOwnFilesystem(t *testing.T) {
	r := newRig(t)
	r.o.Standby = standbyRig(t, r)
	r.host.mountPoints = []string{r.o.Standby.DataDir}
	if _, err := Archive(r.o); err == nil || !strings.Contains(err.Error(), "own filesystem") {
		t.Fatalf("err = %v", err)
	}
}

func TestRollbackNamesAStandbyPathThatWasNotThere(t *testing.T) {
	r := newRig(t)
	r.o.Standby = standbyRig(t, r)
	dir, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if err := Begin(dir); err != nil {
		t.Fatal(err)
	}
	os.Remove(r.o.Standby.NodeYAML) // taken away by hand after the archive
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, &fakeEngine{host: r.host}, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	if !strings.Contains(out.String(), "node file "+r.o.Standby.NodeYAML+" was not there and no earlier run moved it") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestArchiveRefusesAStandbyThatSharesPathsWithTheOldNode(t *testing.T) {
	for name, edit := range map[string]func(r *rig, h *StandbyHome){
		"same node file":  func(r *rig, h *StandbyHome) { h.NodeYAML = r.o.NodeYAML },
		"same data":       func(r *rig, h *StandbyHome) { h.DataDir = r.o.DataDir },
		"data inside old": func(r *rig, h *StandbyHome) { h.DataDir = filepath.Join(r.o.DataDir, "new") },
		"old data inside": func(r *rig, h *StandbyHome) { h.DataDir = r.root },
		"the old unit": func(r *rig, h *StandbyHome) {
			h.Unit = "sfcd.service"
			h.UnitFile = filepath.Join(r.root, "systemd", "sfcd.service")
		},
		"unit file mismatch": func(r *rig, h *StandbyHome) { h.UnitFile = filepath.Join(r.root, "systemd", "other.service") },
		"relative path":      func(r *rig, h *StandbyHome) { h.NodeYAML = "new.yaml" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			h := standbyRig(t, r)
			edit(r, h)
			r.o.Standby = h
			if _, err := Archive(r.o); err == nil {
				t.Fatal("archived a standby that overlaps the old node")
			}
		})
	}
}

func TestRollbackWithoutAStandbyTouchesNoStandbyUnit(t *testing.T) {
	r, dir, eng := rolled(t)
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	for _, c := range r.host.calls {
		if strings.Contains(c, "disable") {
			t.Fatalf("unexpected call %q", c)
		}
	}
}

// rolledStandby is a rolled node that also had a standby sfcd running: its
// secret-input tmpfs is mounted below the standby's data directory.
func rolledStandby(t *testing.T) (*rig, string, *fakeEngine, string) {
	t.Helper()
	r := newRig(t)
	r.o.Standby = standbyRig(t, r)
	dir, err := Archive(r.o)
	if err != nil {
		t.Fatal(err)
	}
	if err := Begin(dir); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(r.o.DataDir)
	write(t, filepath.Join(r.o.DataDir, "control", "raft.db"), "0.2 raft")
	r.host.calls = nil
	r.host.active = map[string]bool{"sfvd.service": true, "sfcd.service": true, "sfed.service": true, "sfcd-new.service": true}
	r.host.engineUp = true
	inputs := filepath.Join(r.o.Standby.DataDir, "workload", "inputs-memory")
	r.host.mounts = []string{inputs}
	return r, dir, &fakeEngine{host: r.host}, inputs
}

func TestRollbackUnmountsWhatTheStandbyMountedBeforeItMovesItsDataAside(t *testing.T) {
	r, dir, eng, inputs := rolledStandby(t)
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	if len(r.host.mounts) != 0 {
		t.Fatalf("still mounted: %v", r.host.mounts)
	}
	u, m := slices.Index(r.host.calls, "unmount inputs-memory"), slices.Index(r.host.calls, "stop sfed.service")
	if u < 0 || u > m {
		t.Fatalf("the standby's tmpfs was not unmounted before sfed stopped: %v (%s)", r.host.calls, inputs)
	}
}

func TestRollbackRefusesWhenTheStandbysMountCannotBeUnmounted(t *testing.T) {
	r, dir, eng, inputs := rolledStandby(t)
	r.host.busy = map[string]bool{inputs: true}
	var out bytes.Buffer
	err := Rollback(opts(r, dir, eng, &out))
	if err == nil || !strings.Contains(err.Error(), inputs) {
		t.Fatalf("err = %v", err)
	}
	if _, e := os.Lstat(r.o.Standby.DataDir); e != nil {
		t.Fatal("the standby's data was moved although its mount stays")
	}
}

func TestRollbackRefusesWhileAContainerUsesAPathBelowTheStandbysData(t *testing.T) {
	r, dir, eng, _ := rolledStandby(t)
	r.host.used = []UsedPath{{Name: "new-web", Paths: []string{filepath.Join(r.o.Standby.DataDir, "workload", "volumes", "v1")}}}
	var out bytes.Buffer
	err := Rollback(opts(r, dir, eng, &out))
	if err == nil || !strings.Contains(err.Error(), "new-web") {
		t.Fatalf("err = %v", err)
	}
	if _, e := os.Lstat(r.o.Standby.DataDir); e != nil {
		t.Fatal("the standby's data was moved while a container uses it")
	}
}

func TestDryRunNamesTheStandbysMountsAndBlockingContainers(t *testing.T) {
	r, dir, eng, inputs := rolledStandby(t)
	r.host.used = []UsedPath{{Name: "new-web", Paths: []string{filepath.Join(r.o.Standby.DataDir, "workload", "volumes", "v1")}}}
	var out bytes.Buffer
	o := opts(r, dir, eng, &out)
	o.Dry = true
	if err := Rollback(o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), inputs) || !strings.Contains(out.String(), "BLOCKED") || !strings.Contains(out.String(), "new-web") || len(r.host.calls) != 0 {
		t.Fatalf("%s %v", out.String(), r.host.calls)
	}
}

const (
	idA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	idB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	idC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

func TestRollbackMarksTheContainersStoppedForTheCutoverInTheRestoredStateDirectory(t *testing.T) {
	r, dir, eng, _ := rolledStandby(t)
	// 0.2 recorded stops in its own data directory (the node's, or the standby's),
	// and the same container may appear in both.
	r.stops.recorded = map[string][]string{r.o.DataDir: {idB, idA}, r.o.Standby.DataDir: {idC, idA}}
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	got := slices.Clone(r.stops.written[r.o.DataDir])
	slices.Sort(got)
	if !slices.Equal(got, []string{idA, idB, idC}) || len(r.stops.written) != 1 {
		t.Fatalf("written: %v", r.stops.written)
	}
	if !strings.Contains(out.String(), "3 containers were stopped for the cutover") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestADamagedCutoverRecordIsNamedAndDoesNotStopTheRollback(t *testing.T) {
	r, dir, eng, _ := rolledStandby(t)
	r.stops.recorded = map[string][]string{r.o.Standby.DataDir: {idA}}
	r.stops.damaged = map[string]bool{r.o.DataDir: true}
	var out bytes.Buffer
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	if !strings.Contains(out.String(), "in "+r.o.DataDir+" is damaged") {
		t.Fatalf("the damaged record was not named:\n%s", out.String())
	}
	if !slices.Equal(r.stops.written[r.o.DataDir], []string{idA}) {
		t.Fatalf("the readable record was lost: %v", r.stops.written)
	}
}

// The list is read before the 0.2 state is moved and written after the restore;
// a run that stopped between the two still has it.
func TestAResumedRollbackStillWritesTheKeptStopList(t *testing.T) {
	r, dir, eng, _ := rolledStandby(t)
	r.stops.recorded = map[string][]string{r.o.DataDir: {idA}}
	r.stops.failWrite = errors.New("disk full")
	var out bytes.Buffer
	err := Rollback(opts(r, dir, eng, &out))
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	// The 0.2 record is gone with the state that moved aside; the kept copy remains.
	r.stops.recorded = nil
	r.stops.failWrite = nil
	out.Reset()
	if err := Rollback(opts(r, dir, eng, &out)); err != nil {
		t.Fatal(err, out.String())
	}
	if !slices.Equal(r.stops.written[r.o.DataDir], []string{idA}) {
		t.Fatalf("written: %v", r.stops.written)
	}
}

func TestRollbackWithoutAWayToReadTheCutoverRecordRefuses(t *testing.T) {
	r, dir, eng, _ := rolledStandby(t)
	o := opts(r, dir, eng, &bytes.Buffer{})
	o.Stops = nil
	if err := Rollback(o); err == nil {
		t.Fatal("a rollback that cannot read the record went on")
	}
}

func TestDryRunSaysItWillMarkTheStoppedContainers(t *testing.T) {
	r, dir, eng, _ := rolledStandby(t)
	var out bytes.Buffer
	o := opts(r, dir, eng, &out)
	o.Dry = true
	if err := Rollback(o); err != nil || !strings.Contains(out.String(), "mark the containers 0.2 stopped for the cutover") || len(r.stops.written) != 0 {
		t.Fatalf("%v\n%s", err, out.String())
	}
}
