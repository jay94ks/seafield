// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/firewall"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodearchive"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/sfcp/sfcptest"
)

// startedNames reads the source for every background start the table must
// name: goLoop loops, member steps, node jobs and the workers that ask
// holdsOff.
func startedNames(t *testing.T) []string {
	t.Helper()
	var names []string
	files, _ := filepath.Glob("*.go")
	scan := func(file, prefix string, re *regexp.Regexp) {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(src), -1) {
			names = append(names, prefix+m[1])
		}
	}
	for _, f := range files {
		if len(f) > 8 && f[len(f)-8:] == "_test.go" {
			continue
		}
		scan(f, "loop:", regexp.MustCompile(`r\.goLoop\("([a-z-]+)"`))
		scan(f, "", regexp.MustCompile(`holdsOff\("(worker:[a-z-]+)"\)`))
		scan(f, "request:", regexp.MustCompile(`refuseInStandby\("([a-z-]+)"\)`))
	}
	scan("member_loop.go", "member:", regexp.MustCompile(`\{name: "([a-z-]+)"`))
	scan("modules.go", "step:", regexp.MustCompile(`\{name: "([a-z-]+)"`))
	scan("nodejobs.go", "job:", regexp.MustCompile(`\{name: "([a-z ]+)", job:`))
	slices.Sort(names)
	return slices.Compact(names)
}

func TestStandbyTableNamesEveryBackgroundStart(t *testing.T) {
	started := startedNames(t)
	if len(started) < 25 {
		t.Fatalf("found only %d starts: the scan lost them: %v", len(started), started)
	}
	for _, n := range started {
		if _, ok := standbyRuns[n]; !ok {
			t.Errorf("%s starts in the background but standbyRuns does not say whether it runs in standby", n)
		}
	}
	for _, n := range standbyNames() {
		if !slices.Contains(started, n) {
			t.Errorf("standbyRuns names %s, which nothing starts", n)
		}
	}
}

func TestStandbyHoldsOffWhatTheTableSaysAndOnlyInStandby(t *testing.T) {
	on, off := &Runtime{standby: true}, &Runtime{}
	for name, runs := range standbyRuns {
		if on.holdsOff(name) == runs {
			t.Errorf("%s: standby holds off %v, the table says runs %v", name, on.holdsOff(name), runs)
		}
		if off.holdsOff(name) {
			t.Errorf("%s is held off outside standby", name)
		}
	}
	if !on.holdsOff("loop:not-in-the-table") {
		t.Error("a name the table lacks must be held off")
	}
}

func TestStandbyLoopsStartOnlyTheOnesThatRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &Runtime{standby: true, ctx: ctx, cancel: cancel}
	var ran, held atomic.Int32
	r.goLoop("log-prune", time.Hour, nil, loopRunFirst, func() { ran.Add(1) })
	r.goLoop("vps", time.Hour, nil, loopRunFirst, func() { held.Add(1) })
	r.goLoop("node-memory", time.Hour, nil, loopRunFirst, func() { held.Add(1) })
	time.Sleep(50 * time.Millisecond)
	cancel()
	r.wg.Wait()
	if ran.Load() != 1 || held.Load() != 0 {
		t.Fatalf("ran %d (want 1), held-off loops ran %d (want 0)", ran.Load(), held.Load())
	}
}

func TestStandbyConfigTurnsEveryModuleAndServerSettingOffWithoutTouchingTheFile(t *testing.T) {
	web := &config.ClusterAppWeb{Enabled: true}
	c := config.Node{Standby: true, Modules: map[string]config.Module{"network": {Enabled: true}, "workload": {Enabled: true}, "ingress": {Enabled: true}},
		Containers: config.NodeContainers{Enabled: true}, Firewall: config.NodeFirewall{Managed: true}, NodeShell: config.NodeShell{SSHEndpoint: "127.0.0.1:22"}, ClusterApps: config.ClusterApps{Web: web}}
	got := standbyConfig(c)
	for name, m := range got.Modules {
		if m.Enabled {
			t.Errorf("module %s is on in standby", name)
		}
	}
	if got.Containers.Enabled || got.Firewall.Managed || got.NodeShell.SSHEndpoint != "" || got.ClusterApps.Web != nil {
		t.Fatalf("a server-wide setting is still on: %+v", got)
	}
	if !c.Modules["network"].Enabled || !c.Containers.Enabled || !c.Firewall.Managed || c.ClusterApps.Web == nil {
		t.Fatal("standbyConfig changed the settings it was given")
	}
}

func TestCutoverMarkerHoldsTheSweepUntilItIsClosed(t *testing.T) {
	dir := t.TempDir()
	if cutoverOpen(dir) {
		t.Fatal("a fresh data folder has an open cutover")
	}
	if err := OpenCutover(dir); err != nil || !cutoverOpen(dir) {
		t.Fatalf("OpenCutover: %v", err)
	}
	r := &Runtime{stateDir: dir}
	r.sweepForeignDevices() // holds before it looks at any device or journal
	if r.foreignDevicesSwept {
		t.Fatal("the sweep ran while the cutover was open")
	}
	was, err := CloseCutover(dir)
	if err != nil || !was || cutoverOpen(dir) {
		t.Fatalf("CloseCutover = %v, %v", was, err)
	}
	if was, err = CloseCutover(dir); err != nil || was {
		t.Fatalf("closing twice = %v, %v", was, err)
	}
}

func TestStandbyRefusesTheAdoptCheckWithItsOwnReason(t *testing.T) {
	_, err := (&Runtime{standby: true}).answerAdoptCheck(context.Background(), nil, []byte("{}"))
	if !errors.Is(err, sfcp.ErrAdmission) {
		t.Fatalf("err = %v, want the admission refusal", err)
	}
}

// goStatements counts the go statements of each non-test file of this package.
// A new one fails TestEveryGoStatementIsCountedAgainstTheStandbyList until it
// is decided: either a table name in standbyRuns starts it, or it only runs
// when a module that standby turns off is on, or it answers a request or a
// session. Then raise the count here.
var goStatements = map[string]int{
	"alarms.go":                     1,
	"app_secret_socket.go":          1,
	"checker_preparation_worker.go": 1,
	"cluster_app_port.go":           4,
	"cluster_app_resolver.go":       1,
	"cluster_apps.go":               1,
	"cluster_images.go":             1,
	"container_session.go":          3,
	"engine_session.go":             4,
	"holder_receipts.go":            1, // asks the holders of a removal plan, only while a request is being answered
	"vps_engine.go":                 1, // feeds the engine bundle into the SSH session of a VPS being set up
	"image_build_folder.go":         2,
	"image_build_loop.go":           6,
	"image_build_state.go":          1,
	"image_first.go":                1,
	"live_holds.go":                 2,
	"live_pool.go":                  1,
	"live_sync.go":                  3,
	"login_records.go":              1,
	"logs_clear.go":                 1,
	"loops.go":                      1,
	"member_loop.go":                1,
	"mesh_links.go":                 1,
	"modules.go":                    5,
	"node_disks.go":                 1,
	"node_key.go":                   1,
	"node_shell.go":                 2,
	"nodejobs.go":                   1,
	"old_containers.go":             1,
	"registry_maintenance.go":       1,
	"route_admission.go":            2,
	"runtime.go":                    4,
	"standalone_attach.go":          1,
	"tunnel.go":                     1,
	"tunnel_runtime.go":             1,
	"upstream_dns_log.go":           1,
	"volume_state.go":               1,
	"vpn_announce.go":               1,
	"vpn_node.go":                   2,
	"vpnd_service.go":               2,
	"vps_ssh.go":                    2,
}

func TestEveryGoStatementIsCountedAgainstTheStandbyList(t *testing.T) {
	re := regexp.MustCompile(`(?m)^\s*(go func|go r\.|go [a-zA-Z_.]+\()|[;{] go func`)
	files, _ := filepath.Glob("*.go")
	got := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(re.FindAll(src, -1)); n > 0 {
			got[f] = n
		}
	}
	for f, n := range got {
		if goStatements[f] != n {
			t.Errorf("%s has %d go statements, the standby list says %d: decide the new one (see goStatements)", f, n, goStatements[f])
		}
	}
	for f, n := range goStatements {
		if got[f] != n {
			t.Errorf("%s: the standby list says %d go statements, the file has %d", f, n, got[f])
		}
	}
}

// A standby sfcd on a server that runs another cluster must write nothing
// outside its own data folder: no nft or ip command, no engine call, no engine
// socket of its own, no file outside data. The node file asks for everything to
// be on; standby holds it off. The shims stand in for the host's tools and
// record every call; the fake engine records every connection.
func TestStandbyRuntimeTouchesNothingOutsideItsData(t *testing.T) {
	root := t.TempDir()
	// The old cluster's SFC-INPUT chain is on this server: any write to the
	// firewall, even to take that chain out, is a failure.
	host := &recordingFirewall{}
	was := firewall.Real
	firewall.Real = host
	defer func() { firewall.Real = was }()
	bin, record := filepath.Join(root, "bin"), filepath.Join(root, "record")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"nft", "ip", "iptables", "ip6tables", "sysctl", "systemctl", "ssh-keygen", "mount", "umount", "mkfs.ext4", "modprobe", "sudo", "visudo"} {
		script := "#!/bin/sh\necho \"" + tool + " $*\" >> " + record + "\n"
		if err := os.WriteFile(filepath.Join(bin, tool), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	engineAPI := filepath.Join(root, "sfed.sock")
	ln, err := net.Listen("unix", engineAPI)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var dialed atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dialed.Add(1)
			_ = c.Close()
		}
	}()

	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	c := config.Node{Version: 1, Standby: true, Modules: map[string]config.Module{"network": {Enabled: true}, "workload": {Enabled: true}, "ingress": {Enabled: true}},
		Containers: config.NodeContainers{Enabled: true}, Firewall: config.NodeFirewall{Managed: true}}
	c.Node.ID, c.Node.Listen = "node-0", sfcptest.Port(t)
	c.Node.StateDir, c.Node.IdentityDir = filepath.Join(root, "data"), filepath.Join(root, "data", "identity")
	c.EngineAPI, c.EngineSocket = "unix://"+engineAPI, filepath.Join(root, "sfcd-engine.sock")
	ctx := context.Background()
	if _, err = Initialize(ctx, c, admin.Public, "init-standby"); err != nil {
		t.Fatal(err)
	}
	r, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err = r.InstallConfiguration(ctx); err != nil {
		t.Fatal(err)
	}
	if err = r.ListenEngine(c.EngineSocket); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)

	if b, _ := os.ReadFile(record); len(b) != 0 {
		t.Errorf("standby ran host tools:\n%s", b)
	}
	if n := host.writes.Load(); n != 0 {
		t.Errorf("standby wrote to the firewall %d times", n)
	}
	if n := dialed.Load(); n != 0 {
		t.Errorf("standby dialed the engine %d times", n)
	}
	if _, err := os.Stat(c.EngineSocket); err == nil {
		t.Error("standby opened an engine socket")
	}
	r.dnsMu.Lock()
	dnsOpen, networkOpen := r.dns != nil, r.network != nil
	r.dnsMu.Unlock()
	if dnsOpen || networkOpen {
		t.Errorf("standby opened the app DNS owner (%v) or the network module (%v): it would answer names the old cluster owns", dnsOpen, networkOpen)
	}
	left, _ := filepath.Glob(filepath.Join(root, "*"))
	for _, f := range left {
		switch filepath.Base(f) {
		case "bin", "data", "sfed.sock":
		default:
			t.Errorf("standby left %s outside its data folder", f)
		}
	}
}

// recordingFirewall is a server whose SFC-INPUT chain exists (the old
// cluster's) and which counts every write.
type recordingFirewall struct{ writes atomic.Int32 }

func (h *recordingFirewall) State(context.Context, int) (firewall.ChainState, error) {
	return firewall.ChainState{Exists: true, Count: 3, Jumps: 1, First: true}, nil
}
func (h *recordingFirewall) Write(context.Context, map[int][]firewall.Line) error {
	h.writes.Add(1)
	return nil
}
func (h *recordingFirewall) Operator(context.Context) ([]string, bool, error) { return nil, false, nil }

// A marker that cannot be read is still open: only a missing one is closed.
func TestCutoverMarkerThatCannotBeReadStaysOpen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !cutoverOpen(file) {
		t.Fatal("a marker whose folder is a file counts as closed: the sweep would run")
	}
}

// The user requests that act on this server are refused in standby with the
// admission error, and refused nowhere else.
func TestStandbyRefusesTheRequestsThatActOnTheServer(t *testing.T) {
	for _, name := range []string{"node-disk", "node-firewall", "node-shell", "volume-transfer"} {
		if err := (&Runtime{standby: true}).refuseInStandby(name); !errors.Is(err, sfcp.ErrAdmission) {
			t.Errorf("%s in standby: %v", name, err)
		}
		if err := (&Runtime{}).refuseInStandby(name); err != nil {
			t.Errorf("%s outside standby: %v", name, err)
		}
	}
}

// adopt-network and adopt-app are Raft data: the reducer accepts them in every
// cluster and decides nothing by the node's standby. What makes them real on a
// server (the bridge, the containers) is the managed pass and the cluster-app
// steps, which standby holds off, so nothing of them is materialized until
// standby is turned off.
func TestStandbyHoldsTheStepsThatMaterializeAdoptedNetworksAndApps(t *testing.T) {
	r := &Runtime{standby: true}
	for _, step := range []string{"managed", "system-network", "bridge-closures", "network-leaves", "cluster-apps", "root-containers", "registries"} {
		if !r.holdsOff("step:" + step) {
			t.Errorf("step %s runs in standby", step)
		}
	}
}

// After dns-records are adopted the old cluster still owns the names, so a
// node standing by must publish none of them and answer none of them. The
// answering side is the app DNS owner, which opens only inside the network
// module (standbyConfig turns it off) and whose managed pass is the table row
// "step:managed"; the publishing side is the web, which standbyConfig clears
// with the other cluster apps.
func TestStandbyPublishesNoDNSRecordAndAnswersNone(t *testing.T) {
	r := &Runtime{standby: true}
	if !r.holdsOff("step:managed") {
		t.Error("the managed pass, which serves DNS, runs in standby")
	}
	if err := r.openAppDNS(); !errors.Is(err, deployment.ErrInputs) || r.dns != nil {
		t.Errorf("a standby node opened the app DNS owner: %v", err)
	}
	got := standbyConfig(config.Node{Standby: true,
		Modules:     map[string]config.Module{"network": {Enabled: true}},
		ClusterApps: config.ClusterApps{Web: &config.ClusterAppWeb{Enabled: true}}})
	if got.Modules["network"].Enabled || got.ClusterApps.Web != nil {
		t.Errorf("standby keeps the network module or the web, which publish and answer records: %+v", got)
	}
}

// The first start without standby records the switch in the marker, and a later
// start with `standby: true` back in the node file does not make it "open"
// again: the standby reset then refuses, and the state stays where it is.
func TestFirstStartWithoutStandbyMarksTheCutoverSwitchedAndItStaysSo(t *testing.T) {
	root := t.TempDir()
	was := firewall.Real
	firewall.Real = &recordingFirewall{}
	defer func() { firewall.Real = was }()
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	c := config.Node{Version: 1, Standby: true}
	c.Node.ID, c.Node.Listen = "node-0", sfcptest.Port(t)
	c.Node.StateDir, c.Node.IdentityDir = filepath.Join(root, "data"), filepath.Join(root, "data", "identity")
	if _, err = Initialize(context.Background(), c, admin.Public, "init-switch"); err != nil {
		t.Fatal(err)
	}
	start := func(standby bool) {
		t.Helper()
		c.Standby = standby
		r, err := Open(c)
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
	}
	marker := func() string {
		t.Helper()
		got, err := nodearchive.ReadCutover(c.Node.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	start(true)
	if got := marker(); got != nodearchive.CutoverOpen {
		t.Fatalf("after a standby start the marker says %q", got)
	}
	start(false)
	if got := marker(); got != nodearchive.CutoverSwitched {
		t.Fatalf("after the first start without standby the marker says %q", got)
	}
	start(true) // the node file got `standby: true` back
	if got := marker(); got != nodearchive.CutoverSwitched {
		t.Fatalf("a standby start wrote the marker back to %q", got)
	}
	host := &resetHost{}
	if _, err = nodearchive.ResetStandby(nodearchive.ResetOptions{Host: host, StateDir: c.Node.StateDir, Unit: "sfcd-new.service"}); !errors.Is(err, nodearchive.ErrSwitched) {
		t.Fatalf("the reset of a cluster that was in service: %v", err)
	}
	if _, err = os.Stat(filepath.Join(c.Node.StateDir, "identity")); err != nil {
		t.Fatalf("the state is not where it was: %v", err)
	}
}

// resetHost answers the standby reset's questions for a stopped unit and a
// plain directory.
type resetHost struct{ nodearchive.Host }

func (*resetHost) Active(string) (bool, error)          { return false, nil }
func (*resetHost) IsMountPoint(string) (bool, error)    { return false, nil }
func (*resetHost) MountsBelow(string) ([]string, error) { return nil, nil }
