// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/nodearchive"
	"github.com/moby/moby/client"
	"golang.org/x/sys/unix"
)

const (
	archiveRoot  = "/var/lib/sfc-archive"
	sfcdSocket   = "/run/sfcd.sock"
	vpnStateDir  = "/var/lib/sfvd"
	daemonJSON   = "/etc/sfe/daemon.json"
	unitDir      = "/lib/systemd/system"
	archiveUsage = "usage: sfcd --config NODE.yaml archive --debs DIR [--standby-config NEW.yaml --standby-unit UNIT] [--dry-run] | archive --begin DIR | archive --check DIR"
)

// runArchive is `sfcd archive`: take the archive of this 0.1.2.x node with its
// sfcd stopped, check an archive before the roll begins (--begin) or only
// check it (--check). It needs no daemon.
func runArchive(args []string, file string, out, diagnostic io.Writer) int {
	f := flag.NewFlagSet("archive", flag.ContinueOnError)
	f.SetOutput(diagnostic)
	debs := f.String("debs", "", "directory with the debs of the installed sfc packages")
	dry := f.Bool("dry-run", false, "print the size of every directory and the free disk; write nothing")
	begin := f.String("begin", "", "archive directory: check it and mark the roll as begun on this node")
	check := f.String("check", "", "archive directory: check it and that the old sfcd has not run since")
	standbyConfig := f.String("standby-config", "", "node YAML of the standby sfcd (the new cluster waiting beside this node's); a rollback takes its unit, node file and data directory away")
	standbyUnit := f.String("standby-unit", "", "unit name of the standby sfcd, e.g. sfcd-new.service (with --standby-config)")
	stopApps := f.Bool("stop-cluster-apps", false, "stop the running cluster apps (the web) first; without it a running one refuses the archive")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return fail(diagnostic, err, 2)
	}
	if f.NArg() != 0 || os.Geteuid() != 0 {
		return fail(diagnostic, errors.New(archiveUsage+" (as root)"), 2)
	}
	switch {
	case *begin != "":
		if err := nodearchive.Begin(*begin); err != nil {
			return fail(diagnostic, err, 1)
		}
		fmt.Fprintln(out, "the archive is whole and the old sfcd has not run since: the roll may begin on this node")
		return 0
	case *check != "":
		if _, err := nodearchive.Verify(*check); err != nil {
			return fail(diagnostic, err, 1)
		}
		if err := nodearchive.CheckLive(*check); err != nil {
			return fail(diagnostic, err, 1)
		}
		fmt.Fprintln(out, "the archive is whole and the old sfcd has not run since")
		return 0
	}
	if file == "" || *debs == "" {
		return fail(diagnostic, errors.New(archiveUsage), 2)
	}
	c, err := config.LoadNode(file)
	if err != nil {
		return fail(diagnostic, err, 2)
	}
	self, err := os.Executable()
	if err != nil {
		return fail(diagnostic, err, 1)
	}
	var standby *nodearchive.StandbyHome
	if (*standbyConfig == "") != (*standbyUnit == "") {
		return fail(diagnostic, errors.New("--standby-config and --standby-unit go together"), 2)
	}
	if *standbyConfig != "" {
		sc, err := config.LoadNode(*standbyConfig)
		if err != nil {
			return fail(diagnostic, fmt.Errorf("standby node file: %w", err), 2)
		}
		unitFile, err := fragmentPath(*standbyUnit)
		if err != nil {
			return fail(diagnostic, err, 2)
		}
		standby = &nodearchive.StandbyHome{Unit: *standbyUnit, UnitFile: unitFile, NodeYAML: *standbyConfig, DataDir: sc.Node.StateDir}
	}
	dir, err := nodearchive.Archive(nodearchive.Options{
		Host: systemHost{}, Root: archiveRoot, Node: string(c.Node.Name), NodeYAML: file, StopApps: *stopApps, DataDir: c.Node.StateDir, Engine: daemonJSON,
		Units: []string{filepath.Join(unitDir, "sfcd.service"), filepath.Join(unitDir, "sfed.service")},
		Self:  self, Standby: standby, DebDir: *debs, Packages: []string{"sfcd", "sfcli", "sfc-vpn", "sfc-web-image"},
		Dry: *dry, Out: out,
	})
	if err != nil {
		return fail(diagnostic, err, 1)
	}
	if dir != "" {
		fmt.Fprintln(out, "archive:", dir)
	}
	return 0
}

// runRollback is `sfcd rollback`: put the archived state back on this node.
func runRollback(args []string, file string, out, diagnostic io.Writer) int {
	f := flag.NewFlagSet("rollback", flag.ContinueOnError)
	f.SetOutput(diagnostic)
	dir := f.String("archive", "", "the archive directory (default: the newest below "+archiveRoot+")")
	dry := f.Bool("dry-run", false, "verify the archive and print the plan; write nothing")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return fail(diagnostic, err, 2)
	}
	if f.NArg() != 0 || os.Geteuid() != 0 {
		return fail(diagnostic, errors.New("usage: sfcd rollback [--archive DIR] [--dry-run] (as root)"), 2)
	}
	if *dir == "" {
		latest, err := nodearchive.Latest(archiveRoot)
		if err != nil {
			return fail(diagnostic, err, 1)
		}
		*dir = latest
	}
	err := nodearchive.Rollback(nodearchive.RollbackOptions{
		Host: systemHost{}, Engine: lateEngine{}, Stops: engineStops{}, Dir: *dir, VPNDir: vpnStateDir, Out: out, Dry: *dry,
	})
	if err != nil {
		return fail(diagnostic, err, 1)
	}
	return 0
}

// systemHost is the real Host: systemctl, dpkg, the mount table and the engine.
type systemHost struct{}

func runCmd(name string, args ...string) (string, error) {
	b, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(b)))
	}
	return string(b), nil
}

func (systemHost) Active(unit string) (bool, error) {
	b, _ := exec.Command("systemctl", "is-active", unit).Output()
	switch s := strings.TrimSpace(string(b)); s {
	case "active", "activating", "reloading", "deactivating":
		return true, nil
	case "inactive", "failed":
		return false, nil
	default:
		return false, fmt.Errorf("systemctl is-active %s says %q", unit, s)
	}
}

func (systemHost) Installed() ([]nodearchive.Package, error) {
	s, err := runCmd("dpkg-query", "-W", "-f", "${db:Status-Abbrev} ${Package} ${Version}\n")
	if err != nil {
		return nil, err
	}
	return parseInstalled(s), nil
}

// parseInstalled reads dpkg-query output: only packages whose status is "ii"
// (installed). A removed package with leftover config ("rc") is not installed.
func parseInstalled(s string) []nodearchive.Package {
	var out []nodearchive.Package
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		f := strings.Fields(l)
		if len(f) == 3 && strings.HasPrefix(f[0], "ii") {
			out = append(out, nodearchive.Package{Name: f[1], Version: f[2]})
		}
	}
	return out
}

func (systemHost) DebInfo(path string) (nodearchive.Package, error) {
	s, err := runCmd("dpkg-deb", "-f", path, "Package", "Version")
	if err != nil {
		return nodearchive.Package{}, err
	}
	var p nodearchive.Package
	for _, l := range strings.Split(s, "\n") {
		if v, ok := strings.CutPrefix(l, "Package: "); ok {
			p.Name = strings.TrimSpace(v)
		}
		if v, ok := strings.CutPrefix(l, "Version: "); ok {
			p.Version = strings.TrimSpace(v)
		}
	}
	return p, nil
}

func (systemHost) Free(dir string) (uint64, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}

func (systemHost) Stop(unit string) error  { _, err := runCmd("systemctl", "stop", unit); return err }
func (systemHost) Start(unit string) error { _, err := runCmd("systemctl", "start", unit); return err }
func (systemHost) Reload() error           { _, err := runCmd("systemctl", "daemon-reload"); return err }
func (systemHost) Disable(unit string) error {
	_, err := runCmd("systemctl", "disable", unit)
	return err
}
func (systemHost) Install(paths []string) error {
	// Nobody is there to answer: a changed conffile keeps the archived one.
	cmd := exec.Command("dpkg", append([]string{"-i", "--force-downgrade", "--force-confold"}, paths...)...)
	cmd.Env = append(os.Environ(), "DEBIAN_FRONTEND=noninteractive")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("dpkg -i: %w: %s", err, strings.TrimSpace(string(b)))
	}
	return nil
}
func (systemHost) Remove(name string) error { _, err := runCmd("dpkg", "--remove", name); return err }

func mountPoints() ([]string, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		if fields := strings.Fields(sc.Text()); len(fields) > 4 {
			out = append(out, fields[4])
		}
	}
	return out, sc.Err()
}

// MountsBelow lists the mounts strictly below dir.
func (systemHost) MountsBelow(dir string) ([]string, error) {
	all, err := mountPoints()
	var out []string
	for _, p := range all {
		if strings.HasPrefix(p, dir+"/") {
			out = append(out, p)
		}
	}
	return out, err
}

func (systemHost) IsMountPoint(dir string) (bool, error) {
	all, err := mountPoints()
	if err != nil {
		return false, err
	}
	dir = filepath.Clean(dir)
	for _, p := range all {
		if p == dir {
			return true, nil
		}
	}
	return false, nil
}

func (systemHost) RunningContainersBelow(dir string) ([]nodearchive.UsedPath, error) {
	c, err := engine.Open(context.Background(), config.DefaultEngineAPI, "rollback")
	if err != nil {
		return nil, fmt.Errorf("the engine cannot be asked: %w", err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	listed, err := c.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return nil, err
	}
	var out []nodearchive.UsedPath
	for _, it := range listed.Items {
		got, err := c.ContainerInspect(ctx, it.ID)
		if err != nil {
			return nil, err
		}
		u := nodearchive.UsedPath{Name: strings.TrimPrefix(got.Container.Name, "/")}
		for _, m := range got.Container.Mounts {
			if m.Source == dir || strings.HasPrefix(m.Source, dir+"/") {
				u.Paths = append(u.Paths, m.Source)
			}
		}
		if len(u.Paths) > 0 {
			out = append(out, u)
		}
	}
	return out, nil
}

// EngineState lists every container and network of the engine, owned or not.
func (systemHost) EngineState() (nodearchive.EngineState, error) {
	c, err := engine.Open(context.Background(), config.DefaultEngineAPI, "rollback")
	if err != nil {
		return nodearchive.EngineState{}, fmt.Errorf("the engine cannot be asked: %w", err)
	}
	defer c.Close()
	return readEngine(c)
}

func readEngine(c *engine.Client) (nodearchive.EngineState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var st nodearchive.EngineState
	listed, err := c.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return st, err
	}
	for _, it := range listed.Items {
		name := it.ID
		if len(it.Names) > 0 {
			name = strings.TrimPrefix(it.Names[0], "/")
		}
		_, owned := it.Labels["org.sfc.owner"]
		st.Containers = append(st.Containers, nodearchive.EngineContainer{ID: it.ID, Name: name, Owned: owned, Running: it.State == "running", Created: it.Created, Key: it.Labels["org.sfc.key"]})
	}
	nets, err := c.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return st, err
	}
	for _, n := range nets.Items {
		_, owned := n.Labels["org.sfc.owner"]
		st.Networks = append(st.Networks, nodearchive.EngineNetwork{ID: n.ID, Name: n.Name, Owned: owned, Created: n.Created.Unix()})
	}
	vols, err := c.API.VolumeList(ctx, client.VolumeListOptions{})
	if err != nil {
		return st, err
	}
	for _, v := range vols.Items {
		_, owned := v.Labels["org.sfc.owner"]
		st.Volumes = append(st.Volumes, nodearchive.EngineVolume{ID: v.Name, Name: v.Name, Owned: owned, Key: v.Labels["org.sfc.key"]})
	}
	return st, nil
}

// clusterApps lists the running containers that carry the cluster-app label.
func clusterApps(c *engine.Client) ([]string, []string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	listed, err := c.ContainerList(ctx, client.ContainerListOptions{Filters: client.Filters{}.Add("label", "org.sfc.cluster-app")})
	if err != nil {
		return nil, nil, err
	}
	var names, ids []string
	for _, it := range listed.Items {
		ids = append(ids, it.ID)
		n := it.ID
		if len(it.Names) > 0 {
			n = strings.TrimPrefix(it.Names[0], "/")
		}
		names = append(names, n)
	}
	return names, ids, nil
}

func (systemHost) RunningClusterApps() ([]string, error) {
	c, err := engine.Open(context.Background(), config.DefaultEngineAPI, "rollback")
	if err != nil {
		return nil, fmt.Errorf("the engine cannot be asked: %w", err)
	}
	defer c.Close()
	names, _, err := clusterApps(c)
	return names, err
}

func (systemHost) StopClusterApps() error {
	c, err := engine.Open(context.Background(), config.DefaultEngineAPI, "rollback")
	if err != nil {
		return fmt.Errorf("the engine cannot be asked: %w", err)
	}
	defer c.Close()
	_, ids, err := clusterApps(c)
	if err != nil {
		return err
	}
	secs := 30
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, id := range ids {
		if _, err := c.API.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &secs}); err != nil {
			return err
		}
	}
	return nil
}

func (systemHost) Unmount(path string) error { return unix.Unmount(path, 0) }

func (systemHost) SameFilesystem(a, b string) (bool, error) {
	var x, y syscall.Stat_t
	if err := syscall.Stat(a, &x); err != nil {
		return false, err
	}
	if err := syscall.Stat(b, &y); err != nil {
		return false, err
	}
	return x.Dev == y.Dev, nil
}

func (systemHost) SocketReady() error {
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := os.Stat(sfcdSocket); err == nil && st.Mode()&os.ModeSocket != 0 {
			return nil
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("%s did not appear in 90 s", sfcdSocket)
}

// lateEngine opens the engine for each call: sfed stops and starts between the
// steps, so a client kept from an earlier step would be stale. It waits for
// sfed to answer after a start.
type lateEngine struct{}

func (lateEngine) with(f func(*engine.Client) error) error {
	var c *engine.Client
	var err error
	for i := 0; i < 30; i++ {
		if c, err = engine.Open(context.Background(), config.DefaultEngineAPI, "rollback"); err == nil {
			defer c.Close()
			return f(c)
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("the engine does not answer: %w", err)
}

func notFound(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "no such") || strings.Contains(s, "not found")
}

func (l lateEngine) State() (st nodearchive.EngineState, err error) {
	err = l.with(func(c *engine.Client) error {
		var e error
		st, e = readEngine(c)
		return e
	})
	return
}

func (l lateEngine) RemoveContainer(id string) error {
	return l.with(func(c *engine.Client) error {
		return c.ContainerRemove(context.Background(), id, client.ContainerRemoveOptions{Force: true})
	})
}

func (l lateEngine) RemoveNetwork(id string) error {
	return l.with(func(c *engine.Client) error {
		if err := c.NetworkRemove(context.Background(), id); err != nil && !notFound(err) {
			return err
		}
		return nil
	})
}

// fragmentPath is where systemd loaded a unit from: the file a rollback moves
// aside. It is asked of systemd, not guessed, because units live in /etc,
// /lib or /run depending on how they were installed.
func fragmentPath(unit string) (string, error) {
	return unitFragment(unit, func(args ...string) (string, error) { return runCmd("systemctl", args...) })
}

func unitFragment(unit string, run func(args ...string) (string, error)) (string, error) {
	out, err := run("show", "-p", "FragmentPath", "--value", unit)
	if err != nil {
		return "", fmt.Errorf("systemctl show %s: %w", unit, err)
	}
	p := strings.TrimSpace(out)
	if p == "" || !filepath.IsAbs(p) {
		return "", fmt.Errorf("systemd has no unit file for %s (FragmentPath %q); install and enable it first", unit, p)
	}
	return p, nil
}

// engineStops is the engine package's record of the containers stopped for the
// cutover and its list of containers for sfcd to start.
type engineStops struct{}

func (engineStops) Read(stateDir string) ([]string, error) {
	stops, err := engine.ReadCutoverStops(stateDir)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(stops))
	for _, s := range stops {
		ids = append(ids, s.ID)
	}
	return ids, nil
}

func (engineStops) Write(stateDir string, ids []string) error {
	return engine.WriteStoppedList(stateDir, ids)
}
