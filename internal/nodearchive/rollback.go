// SPDX-License-Identifier: Apache-2.0

package nodearchive

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RollbackOptions of Rollback.
type RollbackOptions struct {
	Host   Host
	Engine Engine
	Dir    string // the archive directory
	VPNDir string // /var/lib/sfvd, set aside like the data directory
	Now    func() time.Time
	// Sleep waits between two reads of the app list; time.Sleep when nil.
	Sleep func(time.Duration)
	Out   io.Writer
	Dry   bool
	// Stops reads the containers 0.2 recorded as stopped for the cutover and
	// writes the list the old sfcd reads when its engine is back. Required.
	Stops StopRecords
}

// StopRecords is the engine's record of the containers stopped for the cutover
// (engine.ReadCutoverStops) and the list the old sfcd takes as "stopped by the
// engine, start again" (engine.WriteStoppedList).
type StopRecords interface {
	Read(stateDir string) ([]string, error)
	Write(stateDir string, ids []string) error
}

// Steps in order. The marker of a finished step is state/<name>.done. stop is
// not a step: the daemons are stopped on every run until start is done.
const (
	stepRemove     = "remove"       // with sfed up: remove what 0.2 made and stop the cluster apps
	stepStopEngine = "stopengine"   // the mounts and running containers below data are checked, sfed stops
	stepStops      = "cutoverstops" // the containers 0.2 stopped for the cutover are read and kept in the archive
	stepAside      = "aside"
	stepRestore    = "restore"
	stepStopped    = "stoppedlist" // the restored state directory is told which of them to start again
	stepDebs       = "debs"
	stepEngine     = "engine" // sfed starts
	stepStart      = "start"  // sfcd starts
	beganMarker    = "roll-started"
	asideName      = "aside-name"
)

var allSteps = []string{stepRemove, stepStopEngine, stepStops, stepAside, stepRestore, stepStopped, stepDebs, stepEngine, stepStart}

// Begin is the roll's start check, run on each node before the 0.2 packages
// go in: the archive is whole, the old sfcd has not run since it was taken,
// and the archive has not been rolled back to before (a second roll with the
// same archive would find every step marked and do nothing: take a new one).
// It then writes the marker that tells Rollback the live data is allowed to
// differ from the archive.
func Begin(dir string) error {
	if _, err := Verify(dir); err != nil {
		return err
	}
	for _, step := range allSteps {
		if done(dir, step) {
			return refuse("this archive was rolled back to (step %s is marked); take a new archive", step)
		}
	}
	if err := CheckLive(dir); err != nil {
		return err
	}
	return writeSynced(filepath.Join(dir, stateDir, beganMarker), nil)
}

func done(dir, step string) bool {
	_, err := os.Stat(filepath.Join(dir, stateDir, step+".done"))
	return err == nil
}

// writeSynced writes a small file and syncs it and its directory, so it is on
// disk before anything counts on it.
func writeSynced(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func mark(dir, step, sum string) error {
	return writeSynced(filepath.Join(dir, stateDir, step+".done"), []byte(sum+"\n"))
}

// down stops the units and checks that each is down.
func down(h Host, units ...string) error {
	for _, u := range units {
		if on, err := h.Active(u); err != nil {
			return refuse("%s: %v", u, err)
		} else if !on {
			continue
		}
		if err := h.Stop(u); err != nil {
			return refuse("%s cannot be stopped: %v", u, err)
		}
		if on, err := h.Active(u); err != nil || on {
			return refuse("%s is still running after it was stopped (%v)", u, err)
		}
	}
	return nil
}

// Rollback puts the archived state back on this node. It is safe to run
// twice and from any point the roll can stop at: a finished step is skipped,
// the step that stopped is repeated, and until sfcd is started again sfcd and
// sfvd are stopped on every run (a reboot or a started unit must not leave
// sfcd running on a moved data directory).
//
// Order: with sfed up, remove what 0.2 made and stop the cluster apps; check
// that nothing runs or is mounted below the data directory; stop sfed (its
// containers keep running); set the 0.2 state aside; restore; reinstall the
// debs; start sfed; start the old containers; start sfcd (earlier it would
// act on missing or foreign containers).
func Rollback(o RollbackOptions) error {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
	m, err := Verify(o.Dir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(o.Dir, stateDir, beganMarker)); err != nil {
		if err := CheckLive(o.Dir); err != nil {
			return err
		}
		fmt.Fprintln(o.Out, "rollback: the roll never began on this node and the live state is the archived one: nothing to do")
		return nil
	}
	sum, _, err := digest(filepath.Join(o.Dir, manifestName))
	if err != nil {
		return err
	}
	if o.Dry {
		if m.Standby != nil {
			fmt.Fprintf(o.Out, "plan: stop %s, disable it and move %s, %s and %s aside\n", m.Standby.Unit, m.Standby.UnitFile, m.Standby.NodeYAML, m.Standby.DataDir)
		}
		fmt.Fprintln(o.Out, "plan: mark the containers 0.2 stopped for the cutover for the old sfcd to start")
		fmt.Fprintf(o.Out, "plan: remove what 0.2 made, stop the cluster apps; stop sfed; move %s and %s aside; restore %d files; install %d debs; start sfed; start sfcd\n", m.DataDir, o.VPNDir, len(m.Entries), len(m.Debs))
		for _, dir := range dataDirs(m) {
			if mounts, err := o.Host.MountsBelow(dir); err != nil || len(mounts) > 0 {
				fmt.Fprintf(o.Out, "plan: unmount (deepest first) %v %v\n", mounts, err)
			}
			if used, err := o.Host.RunningContainersBelow(dir); err != nil {
				fmt.Fprintf(o.Out, "plan: the running containers cannot be listed: %v\n", err)
			} else if blocking := classify(dir, used, o.Out); len(blocking) > 0 {
				fmt.Fprintf(o.Out, "plan: BLOCKED by running containers below %s (the cluster apps are stopped by the real run): %v\n", dir, blocking)
			}
		}
		return nil
	}
	if !done(o.Dir, stepAside) {
		if mp, err := o.Host.IsMountPoint(m.DataDir); err != nil || mp {
			return refuse("this node cannot be rolled back this way: %s is its own filesystem (%v)", m.DataDir, err)
		}
	}
	name, err := asideFor(o, m)
	if err != nil {
		return err
	}
	// enforce is what must hold before every step.
	enforce := func() error {
		if done(o.Dir, stepStart) {
			return nil
		}
		units := []string{"sfvd.service", "sfcd.service"}
		if m.Standby != nil {
			units = append(units, m.Standby.Unit)
		}
		if err := down(o.Host, units...); err != nil {
			return err
		}
		if done(o.Dir, stepStopEngine) && !done(o.Dir, stepEngine) {
			return down(o.Host, "sfed.service")
		}
		return nil
	}
	began := o.Now()
	if err := noteFirstStop(o.Dir, began); err != nil {
		// The marker only shows the time it took; an emergency command goes on.
		fmt.Fprintf(o.Out, "the first-stop time could not be recorded (%v); the total time will not be shown if this run is resumed\n", err)
	}
	steps := []struct {
		name string
		run  func() error
	}{
		{stepRemove, func() error {
			if err := o.Host.Start("sfed.service"); err != nil {
				return refuse("sfed cannot be started: %v", err)
			}
			live, err := o.Engine.State()
			if err != nil {
				return refuse("the engine cannot be read: %v", err)
			}
			plan := planEngine(m.Engine, live, m.Taken)
			for _, c := range plan.removeContainers {
				if err := o.Engine.RemoveContainer(c.ID); err != nil {
					return refuse("container %s cannot be removed: %v", c.Name, err)
				}
				fmt.Fprintf(o.Out, "removed container %s (made after the archive)\n", c.Name)
			}
			for _, n := range plan.removeNetworks {
				if err := o.Engine.RemoveNetwork(n.ID); err != nil {
					fmt.Fprintf(o.Out, "network %s left: %v\n", n.Name, err)
					continue
				}
				fmt.Fprintf(o.Out, "removed network %s (made after the archive)\n", n.Name)
			}
			for _, n := range plan.notes {
				fmt.Fprintln(o.Out, n)
			}
			if err := o.Host.StopClusterApps(); err != nil {
				return refuse("the cluster apps cannot be stopped: %v", err)
			}
			return nil
		}},
		{stepStopEngine, func() error {
			// Both data directories: the old node's and the standby's, whose
			// sfcd mounts the same secret-input tmpfs below its own.
			for _, dir := range dataDirs(m) {
				used, err := o.Host.RunningContainersBelow(dir)
				if err != nil {
					return refuse("the running containers cannot be listed (sfed down?): %v", err)
				}
				if blocking := classify(dir, used, o.Out); len(blocking) > 0 {
					return refuse("container %s runs and uses a path below %s; stop it first", strings.Join(blocking, ", "), dir)
				}
				// What is still mounted below data has no user left: sfcd mounts a
				// tmpfs for secret inputs there and nothing unmounts it when sfcd stops.
				if err := unmountBelow(o, dir); err != nil {
					return err
				}
			}
			return down(o.Host, "sfed.service")
		}},
		{stepStops, func() error { return keepCutoverStops(o, m) }},
		{stepAside, func() error { return setAside(o, m, name) }},
		{stepRestore, func() error { return restore(o, m) }},
		{stepStopped, func() error { return writeStoppedList(o, m) }},
		{stepDebs, func() error {
			var paths []string
			keep := map[string]bool{}
			for _, d := range m.Debs {
				paths = append(paths, filepath.Join(o.Dir, debsDir, d.File))
				keep[d.Name] = true
			}
			if err := o.Host.Install(paths); err != nil {
				return refuse("the archived debs cannot be installed: %v", err)
			}
			installed, err := o.Host.Installed()
			if err != nil {
				return refuse("the installed packages cannot be listed: %v", err)
			}
			for _, p := range installed {
				if strings.HasPrefix(p.Name, "sfc-") && !keep[p.Name] {
					if err := o.Host.Remove(p.Name); err != nil {
						return refuse("%s cannot be removed: %v", p.Name, err)
					}
					fmt.Fprintf(o.Out, "removed the 0.2 package %s\n", p.Name)
				}
			}
			return o.Host.Reload()
		}},
		{stepEngine, func() error {
			if err := o.Host.Start("sfed.service"); err != nil {
				return refuse("sfed cannot be started: %v", err)
			}
			return nil
		}},
		{stepStart, func() error {
			if err := o.Host.Start("sfcd.service"); err != nil {
				return refuse("sfcd cannot be started: %v", err)
			}
			if err := o.Host.SocketReady(); err != nil {
				return refuse("sfcd did not open its control socket: %v", err)
			}
			fmt.Fprintln(o.Out, "sfcd is up (control socket open); the old cluster serves again with a majority of its voters: check the leader with sfcli")
			fmt.Fprintf(o.Out, "this run took %s from its first stop to sfcd answering\n", o.Now().Sub(began).Round(time.Second))
			if first, ok := firstStop(o.Dir); ok {
				fmt.Fprintf(o.Out, "from the first stop of this rollback (possibly an earlier run) it took %s\n", o.Now().Sub(first).Round(time.Second))
			}
			apps, err := redeployAfterStart(o, m.Engine)
			if err != nil {
				fmt.Fprintf(o.Out, "redeploy: the engine cannot be read, so the app list is not printed: %v\n", err)
				return nil
			}
			printRedeploy(o.Out, apps)
			if len(apps) > 0 {
				fmt.Fprintln(o.Out, "before deploying, check with sfcli app list: sfcd may still restart a container the engine marked as stopped")
			}
			return nil
		}},
	}
	if err := enforce(); err != nil {
		return err
	}
	for _, s := range steps {
		if done(o.Dir, s.name) {
			fmt.Fprintf(o.Out, "step %s: already done\n", s.name)
			continue
		}
		if err := enforce(); err != nil {
			return err
		}
		fmt.Fprintf(o.Out, "step %s\n", s.name)
		if err := s.run(); err != nil {
			return err
		}
		if err := mark(o.Dir, s.name, sum); err != nil {
			return err
		}
	}
	fmt.Fprintln(o.Out, "rollback finished; DNS records and certificates changed on 0.2 are not brought back (the old sfcd puts its own DNS records back when it reconciles); check the voters and the apps")
	return nil
}

// unmountBelow unmounts every mount at or below dir, deepest first, naming
// each. A mount that cannot be unmounted (busy) refuses.
func unmountBelow(o RollbackOptions, dir string) error {
	mounts, err := o.Host.MountsBelow(dir)
	if err != nil {
		return refuse("the mounts below %s cannot be listed: %v", dir, err)
	}
	sort.Slice(mounts, func(i, j int) bool { return len(mounts[i]) > len(mounts[j]) })
	for _, mp := range mounts {
		if err := o.Host.Unmount(mp); err != nil {
			return refuse("%s is mounted below %s and cannot be unmounted: %v", mp, dir, err)
		}
		fmt.Fprintf(o.Out, "unmounted %s\n", mp)
	}
	left, err := o.Host.MountsBelow(dir)
	if err != nil || len(left) > 0 {
		return refuse("%s is still mounted below %s (%v)", strings.Join(left, ", "), dir, err)
	}
	return nil
}

// asideFor is the name the 0.2 state is moved to. It is chosen once and kept
// in the archive's state directory, so a second run puts the VPN state next
// to the same data directory.
func asideFor(o RollbackOptions, m Manifest) (string, error) {
	p := filepath.Join(o.Dir, stateDir, asideName)
	if raw, err := os.ReadFile(p); err == nil && len(raw) > 0 {
		return strings.TrimSpace(string(raw)), nil
	}
	name := m.DataDir + ".0.2-" + o.Now().UTC().Format("20060102T150405Z")
	if err := writeSynced(p, []byte(name+"\n")); err != nil {
		return "", err
	}
	return name, nil
}

const cutoverStopsKept = "cutover-stops.json"

// keepCutoverStops reads, before the 0.2 state is moved aside, the containers
// 0.2 recorded as stopped for the cutover (in each data directory it wrote),
// and keeps their IDs in the archive's state directory so a resumed run still
// has them. A damaged record is named and skipped: it must not stop an
// emergency rollback, and the apps list at the end covers what it would have
// started.
func keepCutoverStops(o RollbackOptions, m Manifest) error {
	if o.Stops == nil {
		return refuse("the rollback was given no way to read the cutover record")
	}
	seen := map[string]bool{}
	var ids []string
	for _, dir := range dataDirs(m) {
		got, err := o.Stops.Read(dir)
		if err != nil {
			fmt.Fprintf(o.Out, "the record of containers stopped for the cutover in %s is damaged (%v): none of them is marked for sfcd to start; deploy their apps again\n", dir, err)
			continue
		}
		for _, id := range got {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	if err := writeSynced(filepath.Join(o.Dir, stateDir, cutoverStopsKept), raw); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "%d containers were stopped for the cutover\n", len(ids))
	if err := keepCutoverTunnels(o, m); err != nil {
		return err
	}
	return nil
}

// writeStoppedList hands the kept IDs to the restored state directory: the old
// sfcd reads them once its engine is back and starts those containers as it
// does after an engine stop. Writing the same IDs again changes nothing.
func writeStoppedList(o RollbackOptions, m Manifest) error {
	raw, err := os.ReadFile(filepath.Join(o.Dir, stateDir, cutoverStopsKept))
	if err != nil {
		return refuse("the containers stopped for the cutover were not kept by the earlier step: %v", err)
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return refuse("the kept list of stopped containers is damaged: %v", err)
	}
	if len(ids) == 0 {
		return nil
	}
	if err := o.Stops.Write(m.DataDir, ids); err != nil {
		return refuse("the list of containers for sfcd to start cannot be written to %s: %v", m.DataDir, err)
	}
	fmt.Fprintf(o.Out, "sfcd will start %d containers stopped for the cutover once its engine answers\n", len(ids))
	return nil
}

// dataDirs are the directories 0.2 may have written below: the node's own and,
// when a standby sfcd waited beside it, the standby's.
func dataDirs(m Manifest) []string {
	if m.Standby == nil {
		return []string{m.DataDir}
	}
	return []string{m.DataDir, m.Standby.DataDir}
}

// setAside moves the data directory and the VPN state to names next to them,
// each on its own: a run that stopped between the two moves finishes the
// other. Nothing is deleted; a target that exists is never overwritten.
func setAside(o RollbackOptions, m Manifest, aside string) error {
	move := func(from, to string) error {
		if _, err := os.Lstat(from); os.IsNotExist(err) {
			return nil // moved by an earlier run, or never there
		}
		if _, err := os.Lstat(to); err == nil {
			return refuse("%s exists already; %s cannot be moved there", to, from)
		}
		same, err := o.Host.SameFilesystem(from, filepath.Dir(to))
		if err != nil || !same {
			return refuse("%s and %s are not on one filesystem (%v)", from, to, err)
		}
		if err := os.Rename(from, to); err != nil {
			return refuse("%s cannot be moved aside: %v", from, err)
		}
		fmt.Fprintf(o.Out, "0.2 state kept at %s\n", to)
		return syncDir(filepath.Dir(to))
	}
	if err := move(m.DataDir, aside); err != nil {
		return err
	}
	if o.VPNDir != "" {
		if err := move(o.VPNDir, aside+".vpn"); err != nil {
			return err
		}
	}
	return setStandbyAside(o, m, aside, move)
}

// setStandbyAside takes the standby sfcd's home away with 0.2: its unit is
// disabled, then its unit file, node file and data directory are renamed in
// the directory they are in (never across filesystems: /etc and the data
// directory are usually not one), with the aside's time suffix and ".aside".
// Nothing is deleted. A path that is gone is told apart: moved by an earlier
// run (its aside exists), or not there when the rollback began.
func setStandbyAside(o RollbackOptions, m Manifest, aside string, _ func(from, to string) error) error {
	h := m.Standby
	if h == nil {
		return nil
	}
	suffix := strings.TrimPrefix(filepath.Base(aside), filepath.Base(m.DataDir)) + ".aside"
	names := [][2]string{{"unit file", h.UnitFile}, {"node file", h.NodeYAML}, {"data directory", h.DataDir}}
	if _, err := os.Lstat(h.UnitFile); err == nil {
		if err := o.Host.Disable(h.Unit); err != nil {
			return refuse("%s cannot be disabled: %v", h.Unit, err)
		}
	}
	for _, n := range names {
		from, to := n[1], n[1]+suffix
		if _, err := os.Lstat(from); err == nil {
			if _, err := os.Lstat(to); err == nil {
				return refuse("%s exists already; the standby %s %s cannot be moved there", to, n[0], from)
			}
			if err := os.Rename(from, to); err != nil {
				return refuse("the standby %s %s cannot be moved aside: %v", n[0], from, err)
			}
			fmt.Fprintf(o.Out, "standby %s kept at %s\n", n[0], to)
			if err := syncDir(filepath.Dir(to)); err != nil {
				return err
			}
			continue
		}
		if _, err := os.Lstat(to); err == nil {
			continue // moved by an earlier run
		}
		fmt.Fprintf(o.Out, "standby %s %s was not there and no earlier run moved it: nothing to move\n", n[0], from)
	}
	return nil
}

// restore recreates the archived directories (empty ones too) with their
// owners and modes, then copies the files back with owner, exact mode and
// modification time, so the restored directory passes CheckLive again. Every
// file and directory is synced before the step counts as done.
func restore(o RollbackOptions, m Manifest) error {
	dirs := slices.Clone(m.Dirs)
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i].Path) < len(dirs[j].Path) })
	for _, d := range dirs {
		if err := os.MkdirAll(d.Path, 0o700); err != nil {
			return refuse("%s cannot be created: %v", d.Path, err)
		}
	}
	for _, e := range m.Entries {
		dst := e.Source
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return refuse("%s cannot be created: %v", filepath.Dir(dst), err)
		}
		if err := copyFile(filepath.Join(o.Dir, filesDir, e.Path), dst); err != nil {
			return refuse("%s cannot be restored: %v", dst, err)
		}
		if err := sameFile(dst, e.SHA256, e.Size); err != nil {
			return err
		}
		if err := os.Chown(dst, e.UID, e.GID); err != nil {
			return refuse("%s: owner %d:%d cannot be set: %v", dst, e.UID, e.GID, err)
		}
		if err := os.Chmod(dst, os.FileMode(e.Mode)); err != nil {
			return refuse("%s: %v", dst, err)
		}
		mt := time.Unix(0, e.ModNS)
		if err := os.Chtimes(dst, mt, mt); err != nil {
			return refuse("%s: %v", dst, err)
		}
	}
	// Deepest first, so a directory's own mode does not stop its children.
	for i := len(dirs) - 1; i >= 0; i-- {
		d := dirs[i]
		if err := os.Chown(d.Path, d.UID, d.GID); err != nil {
			return refuse("%s: owner %d:%d cannot be set: %v", d.Path, d.UID, d.GID, err)
		}
		if err := os.Chmod(d.Path, os.FileMode(d.Mode)); err != nil {
			return refuse("%s: %v", d.Path, err)
		}
		if err := syncDir(d.Path); err != nil {
			return refuse("%s: %v", d.Path, err)
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

const firstStopMarker = "first-stop"

// noteFirstStop records when this rollback first stopped the daemons, once: a
// run that resumes after a failure reports the whole time from there.
func noteFirstStop(dir string, at time.Time) error {
	p := filepath.Join(dir, stateDir, firstStopMarker)
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	return writeSynced(p, []byte(strconv.FormatInt(at.Unix(), 10)+"\n"))
}

func firstStop(dir string) (time.Time, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, stateDir, firstStopMarker))
	if err != nil {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return time.Unix(n, 0), err == nil
}

// redeployAfterStart reads the app list once the socket is open and, while it
// is not empty, again every five seconds for up to a minute: sfcd restarts the
// containers the engine marked as stopped soon after it is up, and those apps
// leave the list. What is still on it after that is printed.
func redeployAfterStart(o RollbackOptions, snap EngineState) ([]RedeployApp, error) {
	var apps []RedeployApp
	for waited := time.Duration(0); ; waited += 5 * time.Second {
		live, err := o.Engine.State()
		if err != nil {
			return nil, err
		}
		apps = redeployList(snap, live)
		if len(apps) == 0 || waited >= time.Minute {
			return apps, nil
		}
		o.Sleep(5 * time.Second)
	}
}
