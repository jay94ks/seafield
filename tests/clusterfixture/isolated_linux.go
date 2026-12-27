// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/jay94ks/seafield/internal/app"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/tests/enginefake"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
)

// A child node listens on this SFCP port in its own namespace.
const childPort = "7443"

// childEnv names the spec file of a child node process; packageEnv marks
// the test process that Main moved into its own namespace.
const (
	childEnv   = "SFC_CLUSTERFIXTURE_CHILD"
	packageEnv = "SFC_CLUSTERFIXTURE_NAMESPACE"
)

// Main runs the test package; in a child node process it runs that node
// instead. A package that uses NewIsolated calls it from TestMain.
//
// As root, the package's tests run in a fresh network namespace of their
// own (Main runs the test binary again there): what node-0 leaves in the
// kernel (TUN devices, routes, nftables rules, bridges) goes away with it,
// and test packages running at once never meet.
func Main(m *testing.M) {
	if spec := os.Getenv(childEnv); spec != "" {
		if err := runChild(spec); err != nil {
			fmt.Fprintln(os.Stderr, "clusterfixture child:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Geteuid() != 0 {
		os.Exit(m.Run())
	}
	if os.Getenv(packageEnv) == "" {
		cmd := exec.Command(os.Args[0], os.Args[1:]...)
		cmd.Env = append(os.Environ(), packageEnv+"=1")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET | syscall.CLONE_NEWNS, Pdeathsig: syscall.SIGKILL}
		signal.Ignore(syscall.SIGINT)
		err := cmd.Run()
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "clusterfixture: test namespace:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if err := ownNamespace(); err != nil {
		fmt.Fprintln(os.Stderr, "clusterfixture: test namespace:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// inOwnNamespace reports whether Main moved this test process into a
// network namespace of its own, where nothing but this package's clusters
// makes links.
func inOwnNamespace() bool { return os.Getenv(packageEnv) != "" }

// sfcLink reports whether name is an sfc TUN ("mt") or bridge ("md")
// device as the network modules name them: two letters and 12 hex digits.
func sfcLink(name string) bool {
	if len(name) != 14 || name[:2] != "mt" && name[:2] != "md" {
		return false
	}
	_, err := hex.DecodeString(name[2:])
	return err == nil
}

// removeLinks deletes the named sfc devices, with their routes. node-0 runs
// in the test's namespace and, like a real server, leaves its TUNs and
// bridges in the kernel when it stops; the next cluster of the package (or
// the next -count round) would find a device of the same network still
// routing the same prefix and stall on it.
func removeLinks(names []string) {
	for _, name := range names {
		if !sfcLink(name) {
			continue
		}
		if link, err := netlink.LinkByName(name); err == nil {
			_ = netlink.LinkDel(link)
		}
	}
}

// ownNamespace finishes a new network namespace for this process: private
// mounts with /sys showing its links, and loopback up.
func ownNamespace() error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("private mounts: %w", err)
	}
	if err := unix.Mount("sysfs", "/sys", "sysfs", 0, ""); err != nil {
		return fmt.Errorf("sysfs: %w", err)
	}
	lo, err := netlink.LinkByName("lo")
	if err != nil {
		return err
	}
	return netlink.LinkSetUp(lo)
}

// hostNet is a bridge in the test's namespace with an address per node:
// node-0 (in the test process) uses the bridge's own, each child a veth.
type hostNet struct {
	bridge string
	prefix netip.Prefix
}

func newHostNet() (*hostNet, error) {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	// A random /24 of the shared address space and a random name, so test
	// packages running at once do not meet.
	n := &hostNet{bridge: "cf" + hex.EncodeToString(b[:]), prefix: netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64 + b[0]&63, b[1], 0}), 24)}
	attrs := netlink.NewLinkAttrs()
	attrs.Name = n.bridge
	link := &netlink.Bridge{LinkAttrs: attrs}
	if err := netlink.LinkAdd(link); err != nil {
		return nil, err
	}
	addr := &netlink.Addr{IPNet: &net.IPNet{IP: n.address(0).AsSlice(), Mask: net.CIDRMask(24, 32)}}
	if err := netlink.AddrAdd(link, addr); err != nil {
		n.close()
		return nil, err
	}
	if err := netlink.LinkSetUp(link); err != nil {
		n.close()
		return nil, err
	}
	return n, nil
}

// address is node i's address: .1 for node-0, .(10+i) for a child.
func (n *hostNet) address(i int) netip.Addr {
	a := n.prefix.Addr().As4()
	a[3] = 1
	if i > 0 {
		a[3] = byte(10 + i)
	}
	return netip.AddrFrom4(a)
}

func (n *hostNet) close() {
	if link, err := netlink.LinkByName(n.bridge); err == nil {
		_ = netlink.LinkDel(link)
	}
}

// connect joins the namespace of process pid to the bridge as node i: a
// veth whose inside end is eth0 with the node's address.
func (n *hostNet) connect(pid, i int) error {
	bridge, err := netlink.LinkByName(n.bridge)
	if err != nil {
		return err
	}
	outside, inside := n.bridge+"h"+strconv.Itoa(i), n.bridge+"c"+strconv.Itoa(i)
	attrs := netlink.NewLinkAttrs()
	attrs.Name, attrs.MasterIndex = outside, bridge.Attrs().Index
	veth := &netlink.Veth{LinkAttrs: attrs, PeerName: inside}
	if err = netlink.LinkAdd(veth); err != nil {
		return err
	}
	peer, err := netlink.LinkByName(inside)
	if err == nil {
		err = netlink.LinkSetNsPid(peer, pid)
	}
	if err == nil {
		err = netlink.LinkSetUp(veth)
	}
	if err != nil {
		return err
	}
	ns, err := netns.GetFromPid(pid)
	if err != nil {
		return err
	}
	h, err := netlink.NewHandleAt(ns)
	_ = ns.Close()
	if err != nil {
		return err
	}
	defer h.Close()
	if peer, err = h.LinkByName(inside); err != nil {
		return err
	}
	if err = h.LinkSetName(peer, "eth0"); err == nil {
		err = h.AddrAdd(peer, &netlink.Addr{IPNet: &net.IPNet{IP: n.address(i).AsSlice(), Mask: net.CIDRMask(24, 32)}})
	}
	if err == nil {
		err = h.LinkSetUp(peer)
	}
	return err
}

// listenerHeld is the file a child leaves next to its socket once
// ListenerStepAfterSurge held a step.
const listenerHeld = "listener-held"

// childSpec is what a child node process needs to join.
type childSpec struct {
	Config config.Node
	// EngineAPI and EngineSocket are not part of a node's config on the
	// wire (config.Node), so the child gets them here.
	EngineAPI, EngineSocket string
	Invitation              membership.Invitation
	Cluster                 [32]byte
	Source                  [32]byte
	// Without are features this child's build leaves out (Without).
	Without []string `json:",omitempty"`
	// LateListener: see ListenerStepAfterSurge.
	LateListener bool `json:",omitempty"`
	// ListenerDelay: see ListenerStepDelayed.
	ListenerDelay time.Duration `json:",omitempty"`
	// Reopen opens the node's existing state, as sfcd does when it starts
	// again, instead of joining (Restart).
	Reopen bool `json:",omitempty"`
	// StartTry is the time between two starts of a stopped container
	// (ShortStartTries).
	StartTry time.Duration `json:",omitempty"`
	// LateGrants delays every renewal of the node's grant table.
	LateGrants time.Duration `json:",omitempty"`
}

// childReady is the child's one line on stdout once it serves.
type childReady struct {
	Key [32]byte
	// Engine is the child's engine socket for the fake engine, "" without one.
	Engine string `json:",omitempty"`
	Error  string `json:",omitempty"`
}

// startChild runs node i as a child process in a new network namespace:
// the namespace is joined to the bridge and the node's engine makes its
// bridges there before the node opens; then the node joins and serves.
func (c *Cluster) startChild(n *Node, i int, inv membership.Invitation) {
	c.t.Helper()
	if err := c.runChild(n, i, childSpec{Invitation: inv}); err != nil {
		c.t.Fatal("child", n.ID, err)
	}
}

// Restart stops child node i and starts it again on its state, as a build
// without the named features (none: the full build). It returns the
// child's error when it does not come up (a build that refuses the state).
func (c *Cluster) Restart(i int, without ...string) error {
	c.t.Helper()
	n := c.Nodes[i]
	if n.child == nil {
		c.t.Fatal("Restart is for NewIsolated children")
	}
	stopChild(n)
	n.child, n.stdin = nil, nil
	// The old namespace goes with the process; so does its veth, but not
	// at once.
	c.Wait("veth of "+n.ID+" gone", func() bool {
		_, err := netlink.LinkByName(c.net.bridge + "h" + strconv.Itoa(i))
		return err != nil
	})
	n.without = without
	return c.runChild(n, i, childSpec{Reopen: true})
}

// Block drops everything between child nodes i and j (both directions) while
// every other pair, and each node's path to node-0, stays up: a network that
// is split between two members only. Unblock lifts it. The rules live in a
// bridge-family nftables table of the test's own namespace, which goes with
// the bridge.
func (c *Cluster) Block(i, j int) {
	c.t.Helper()
	c.blockRules(true, i, j)
}

// Unblock lifts a Block of children i and j.
func (c *Cluster) Unblock(i, j int) {
	c.t.Helper()
	c.blockRules(false, i, j)
}

func (c *Cluster) blockRules(on bool, i, j int) {
	c.t.Helper()
	if c.net == nil || i == 0 || j == 0 || i == j {
		c.t.Fatal("Block and Unblock are for two children of NewIsolated")
	}
	if _, err := exec.LookPath("nft"); err != nil {
		c.t.Skip("nft is not installed")
	}
	table, a, b := c.net.bridge, c.net.address(i), c.net.address(j)
	run := func(args ...string) string {
		out, err := exec.Command("nft", args...).CombinedOutput()
		if err != nil {
			c.t.Fatalf("nft %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	if on {
		run("add", "table", "bridge", table)
		run("add", "chain", "bridge", table, "fw", "{ type filter hook forward priority 0; policy accept; }")
		for _, pair := range [][2]netip.Addr{{a, b}, {b, a}} {
			run("add", "rule", "bridge", table, "fw", "ip", "saddr", pair[0].String(), "ip", "daddr", pair[1].String(), "drop")
		}
		return
	}
	run("delete", "table", "bridge", table)
}

// RestartDaemon is Restart for sfcd alone: the server's network namespace,
// with its links, bridges and containers, stays.
func (c *Cluster) RestartDaemon(i int) error {
	c.t.Helper()
	n := c.Nodes[i]
	if n.child == nil {
		c.t.Fatal("RestartDaemon is for NewIsolated children")
	}
	kept, err := netns.GetFromPid(n.child.Process.Pid)
	if err != nil {
		return err
	}
	stopChild(n)
	n.child, n.stdin, n.kept = nil, nil, kept
	return c.runChild(n, i, childSpec{Reopen: true})
}

// StopDaemon stops sfcd of child node i and keeps its network namespace, for
// StartDaemon.
func (c *Cluster) StopDaemon(i int) error {
	c.t.Helper()
	n := c.Nodes[i]
	if n.child == nil {
		c.t.Fatal("StopDaemon is for NewIsolated children")
	}
	kept, err := netns.GetFromPid(n.child.Process.Pid)
	if err != nil {
		return err
	}
	stopChild(n)
	n.child, n.stdin, n.kept = nil, nil, kept
	return nil
}

// CrashDaemon is StopDaemon with sfcd killed where it stands.
func (c *Cluster) CrashDaemon(i int) error {
	c.t.Helper()
	n := c.Nodes[i]
	if n.child == nil {
		c.t.Fatal("CrashDaemon is for NewIsolated children")
	}
	kept, err := netns.GetFromPid(n.child.Process.Pid)
	if err != nil {
		return err
	}
	if err = n.child.Process.Kill(); err != nil {
		return err
	}
	stopChild(n)
	n.child, n.stdin, n.kept = nil, nil, kept
	return nil
}

// StartDaemon starts a node StopDaemon stopped.
func (c *Cluster) StartDaemon(i int) error {
	c.t.Helper()
	return c.runChild(c.Nodes[i], i, childSpec{Reopen: true})
}

// startIn starts cmd in the network namespace ns, or as it is when ns is 0. A
// process takes the namespace of the thread that starts it.
func startIn(ns netns.NsHandle, cmd *exec.Cmd) error {
	if ns == 0 {
		return cmd.Start()
	}
	runtime.LockOSThread()
	own, err := netns.Get()
	if err != nil {
		runtime.UnlockOSThread()
		return err
	}
	defer own.Close()
	if err = netns.Set(ns); err != nil {
		runtime.UnlockOSThread()
		return err
	}
	err = cmd.Start()
	if back := netns.Set(own); back != nil {
		// The thread cannot be used again: it stays locked and ends with the
		// goroutine.
		return errors.Join(err, back)
	}
	runtime.UnlockOSThread()
	return err
}

// runChild starts n as a child process with spec (its config filled in
// here) and waits for its ready line.
func (c *Cluster) runChild(n *Node, i int, spec childSpec) error {
	c.t.Helper()
	spec.Config, spec.EngineAPI, spec.EngineSocket, spec.Cluster, spec.Source, spec.Without = n.Config, n.Config.EngineAPI, n.Config.EngineSocket, c.ID, c.Nodes[0].Key, n.without
	spec.StartTry = n.startTry
	spec.LateGrants = n.lateGrants
	spec.LateListener = n.lateListener
	spec.ListenerDelay = n.listenerDelay
	raw, err := json.Marshal(spec)
	if err != nil {
		c.t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(n.Socket), "child.json")
	if err = os.WriteFile(file, raw, 0o600); err != nil {
		c.t.Fatal(err)
	}
	cmd := exec.Command(cmp.Or(n.build, os.Args[0]), "-test.run=^$")
	self, err := os.Executable()
	if err != nil {
		c.t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), childEnv+"="+file, enginePeerEnv+"="+self)
	cmd.Stderr = io.MultiWriter(os.Stderr, &n.log)
	flags := uintptr(syscall.CLONE_NEWNS)
	if n.kept == 0 {
		flags |= syscall.CLONE_NEWNET
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: flags, Pdeathsig: syscall.SIGKILL}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.t.Fatal(err)
	}
	if err = startIn(n.kept, cmd); err != nil {
		return err
	}
	n.child, n.stdin = cmd, stdin
	// A kept namespace still has its link to the others.
	if n.kept == 0 {
		if err = c.net.connect(cmd.Process.Pid, i); err != nil {
			c.t.Fatal("child network", n.ID, err)
		}
	} else {
		_ = n.kept.Close()
		n.kept = 0
	}
	n.Engine.UseHost("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/ns/net")
	if _, err = stdin.Write([]byte("go\n")); err != nil {
		c.t.Fatal("child", n.ID, err)
	}
	lines := make(chan childReady, 1)
	go func() {
		var r childReady
		line, err := bufio.NewReader(stdout).ReadBytes('\n')
		if err == nil {
			err = json.Unmarshal(line, &r)
		}
		if err != nil && r.Error == "" {
			r.Error = "no ready line: " + err.Error()
		}
		lines <- r
	}()
	select {
	case r := <-lines:
		if r.Error != "" {
			stopChild(n)
			n.child, n.stdin = nil, nil
			return errors.New(r.Error)
		}
		n.Key = r.Key
		if r.Engine != "" {
			n.Engine.ConnectSFCD(r.Engine)
		}
	case <-c.ctx.Done():
		c.t.Fatal("child", n.ID, c.ctx.Err())
	}
	c.register(n)
	return nil
}

// stopChild closes the child's stdin (it closes its node and exits) and
// kills it if it does not exit soon.
func stopChild(n *Node) {
	cmd := n.child
	_ = n.stdin.Close()
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

// runChild is a child node process: it waits for its namespace to be
// joined, joins the cluster, serves its management socket and reports its
// key, then runs until stdin closes.
func runChild(spec string) error {
	if err := ownNamespace(); err != nil {
		return err
	}
	raw, err := os.ReadFile(spec)
	if err != nil {
		return err
	}
	var s childSpec
	if err = json.Unmarshal(raw, &s); err != nil {
		return err
	}
	s.Config.EngineAPI, s.Config.EngineSocket = s.EngineAPI, s.EngineSocket
	s.Config.AnonymousImages = enginefake.SourceAt(s.EngineAPI)
	if err = leaveOut(s.Without); err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	if _, err = in.ReadString('\n'); err != nil {
		return err
	}
	ready := json.NewEncoder(os.Stdout)
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer cancel()
	var r *app.Runtime
	if s.Reopen {
		if r, err = app.Open(s.Config); err == nil {
			if _, err = r.ResumeInstallation(ctx); err != nil {
				err = errors.Join(err, r.Close())
			}
		}
	} else {
		r, _, err = app.Join(ctx, s.Config, s.Invitation, s.Cluster, s.Source)
	}
	if err == nil {
		r.SimulateBoots(filepath.Join(s.Config.Node.StateDir, "simulated-boot"))
	}
	if err == nil && s.StartTry > 0 {
		r.ShortenStartTries(s.StartTry, 3*s.StartTry)
	}
	if err == nil && s.LateGrants > 0 {
		r.HoldGrants(s.LateGrants)
	}
	if err == nil {
		if err = r.Mesh.ListenUnix(s.Config.Node.ManagementSocket); err != nil {
			_ = r.Close()
		}
	}
	if err != nil {
		_ = ready.Encode(childReady{Error: "start: " + err.Error()})
		return err
	}
	if s.LateListener {
		var surged atomic.Bool
		r.HoldPrepare(func(e deployment.Execution, step deployment.Step) bool {
			wave, ok := e.Replacement()
			if !ok || step.Kind != "ingress" || wave.Waves != 2 {
				return false
			}
			if wave.Wave == 2 && wave.Phase == "surging" {
				surged.Store(true)
			}
			if surged.Load() {
				return false
			}
			_ = os.WriteFile(filepath.Join(filepath.Dir(s.Config.Node.ManagementSocket), listenerHeld), nil, 0o600)
			return true
		})
	}
	if s.ListenerDelay != 0 {
		var first atomic.Int64
		r.HoldPrepare(func(e deployment.Execution, step deployment.Step) bool {
			if _, ok := e.Replacement(); !ok || step.Kind != "ingress" {
				return false
			}
			first.CompareAndSwap(0, time.Now().UnixNano())
			if time.Since(time.Unix(0, first.Load())) >= s.ListenerDelay {
				return false
			}
			_ = os.WriteFile(filepath.Join(filepath.Dir(s.Config.Node.ManagementSocket), listenerHeld), nil, 0o600)
			return true
		})
	}
	engine, _ := listenEngine(r, filepath.Dir(s.Config.Node.ManagementSocket))
	if err = ready.Encode(childReady{Key: r.Identity.Public, Engine: engine}); err != nil {
		_ = r.Close()
		return err
	}
	_, _ = in.ReadString('\n') // until the test closes stdin
	return r.Close()
}

// leaveOut makes this process a build without the named features. Test
// only: it runs in a clusterfixture child process (the test binary), and
// no sfcd build imports tests/clusterfixture, so a production build has no
// way to change buildinfo.Own.
func leaveOut(names []string) error {
	if len(names) == 0 {
		return nil
	}
	var keep []buildinfo.Feature
	for _, f := range buildinfo.Own.List() {
		if !slices.Contains(names, f.String()) {
			keep = append(keep, f)
		}
	}
	own, ok := buildinfo.NewFeatures(keep...)
	if !ok {
		return fmt.Errorf("features without %v", names)
	}
	buildinfo.Own = own
	return nil
}

// childLog keeps what a child wrote to its standard error.
type childLog struct {
	mu sync.Mutex
	b  []byte
}

func (l *childLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b = append(l.b, p...)
	return len(p), nil
}

// LogText is everything child i has logged, over restarts.
func (c *Cluster) LogText(i int) string {
	l := &c.Nodes[i].log
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.b)
}
