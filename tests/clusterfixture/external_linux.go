// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/nodeid"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/tests/enginefake"
	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

// Servers are machines that run sfcd and sfcli built outside the test: each
// is a network namespace joined to the test's bridge, with its own fake
// engine. The namespace and the engine outlive the daemon, so one build can
// be stopped and another started on the same machine.
type Servers struct {
	t    *testing.T
	ctx  context.Context
	net  *hostNet
	root string
	All  []*Server
}

// Server is one machine.
type Server struct {
	Name    string
	Address string
	Engine  *enginefake.Engine
	// Dir holds the files of every build run on this machine.
	Dir    string
	holder *exec.Cmd
}

// holderEnv carries the server's engine socket.
const holderEnv = "SFC_FIXTURE_HOLDER"

// holdNamespace keeps one server's namespaces until its stdin closes.
func holdNamespace() error {
	in := bufio.NewReader(os.Stdin)
	if _, err := in.ReadString('\n'); err != nil {
		return err
	}
	if err := ownNamespace(); err != nil {
		return err
	}
	// A /run of its own, with the server's engine where both builds look
	// for it: servers do not meet in the engine's directory.
	if err := unix.Mount("tmpfs", "/run", "tmpfs", 0, "mode=0755"); err != nil {
		return fmt.Errorf("private /run: %w", err)
	}
	if err := os.Mkdir(filepath.Dir(sfcp.DefaultEngineSocket), 0o755); err != nil {
		return err
	}
	if err := os.Symlink(os.Getenv(holderEnv), strings.TrimPrefix(config.DefaultEngineAPI, "unix://")); err != nil {
		return err
	}
	fmt.Println("ready")
	_, err := io.Copy(io.Discard, in)
	return err
}

const engineProgram = "/usr/local/bin/sfed"

// AsEngine reports whether this process is the installed engine, which is
// what a packaged sfcd admits on its engine socket (the fake engine lives in
// the test process). If it is not, the calling test is run again as that
// program, over a /usr/local/bin only the test's namespace sees, and the
// caller returns.
func AsEngine(t *testing.T) bool {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if self == engineProgram {
		return true
	}
	if !inOwnNamespace() {
		t.Fatal("the package's TestMain must call Main")
	}
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err = unix.Mount("tmpfs", filepath.Dir(engineProgram), "tmpfs", 0, "mode=0755"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(filepath.Dir(engineProgram), unix.MNT_DETACH) })
	if err = os.WriteFile(engineProgram, program, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(engineProgram, "-test.run=^"+t.Name()+"$", "-test.v")
	// Main gives that program a namespace of its own again.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, packageEnv+"=") })
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err = cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return false
}

// NewServers makes the named machines. It needs root, and the package's
// TestMain must call Main.
func NewServers(t *testing.T, ctx context.Context, names ...string) *Servers {
	t.Helper()
	root, err := os.MkdirTemp("", "cf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	bridge, err := newHostNet()
	if err != nil {
		t.Fatal("host network", err)
	}
	t.Cleanup(bridge.close)
	s := &Servers{t: t, ctx: ctx, net: bridge, root: root}
	for i, name := range names {
		s.All = append(s.All, s.start(i+1, name))
	}
	return s
}

func (s *Servers) start(i int, name string) *Server {
	t := s.t
	t.Helper()
	n := &Server{Name: name, Address: s.net.address(i).String(), Dir: filepath.Join(s.root, name)}
	engine, err := enginefake.Start(filepath.Join(n.Dir, "docker"))
	if err != nil {
		t.Fatal(err)
	}
	n.Engine = engine
	t.Cleanup(func() {
		_ = engine.Close()
		if u := engine.Unknown(); len(u) > 0 {
			t.Errorf("%s: Docker calls the fake engine does not know: %v", name, u)
		}
	})
	n.holder = exec.Command(os.Args[0], "-test.run=^$")
	n.holder.Env = append(os.Environ(), holderEnv+"="+strings.TrimPrefix(engine.Endpoint(), "unix://"))
	n.holder.Stderr = os.Stderr
	n.holder.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNET | syscall.CLONE_NEWNS, Pdeathsig: syscall.SIGKILL}
	stdin, err := n.holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := n.holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = n.holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = n.holder.Wait()
	})
	if err = s.net.connect(n.holder.Process.Pid, i); err != nil {
		t.Fatal("server network", name, err)
	}
	engine.UseHost("/proc/" + strconv.Itoa(n.holder.Process.Pid) + "/ns/net")
	if _, err = stdin.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatal("server namespace", name, line, err)
	}
	return n
}

// Command runs a program on the machine.
func (n *Server) Command(program string, args ...string) *exec.Cmd {
	enter := []string{"-t", strconv.Itoa(n.holder.Process.Pid), "-n", "-m", "--", program}
	cmd := exec.Command("nsenter", append(enter, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return cmd
}

// Daemon is one build's sfcd on one machine, with its own state.
type Daemon struct {
	Server *Server
	// Binary is the sfcd program, Config its node file.
	Binary, Config string
	// Socket is the management socket, Listen the SFCP address, Key the
	// node's identity key.
	Socket, Listen, Key string
	Log                 childLog
	cmd                 *exec.Cmd
}

// Daemon writes the node file of the sfcd at binary for this machine, under
// a directory named line, and makes its identity key.
func (s *Servers) Daemon(n *Server, line, binary string, port int, edit ...func(*config.Node)) *Daemon {
	t := s.t
	t.Helper()
	dir := filepath.Join(n.Dir, line)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{Server: n, Binary: binary, Config: filepath.Join(dir, "node.yaml"), Socket: filepath.Join(dir, "d.sock"), Listen: net.JoinHostPort(n.Address, strconv.Itoa(port))}
	c := n.Engine.Node()
	c.Node.Name, c.Node.Listen, c.Node.ManagementSocket = nodeid.Name(n.Name), d.Listen, d.Socket
	if os.Getenv("SFC_FIXTURE_LOGS") != "" {
		c.Diagnostics = config.Diagnostics{Enabled: true, Debug: []string{"all"}}
	}
	// The identity of a node file is always data/identity.
	c.Node.StateDir = filepath.Join(dir, "state")
	keys := filepath.Join(c.Node.StateDir, config.IdentityDirName)
	for _, f := range edit {
		f(&c)
	}
	raw, err := yaml.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(d.Config, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	d.identity(s, "create", keys)
	out := d.identity(s, "show", keys)
	for _, field := range strings.FieldsFunc(out, func(r rune) bool { return !strings.ContainsRune("0123456789abcdef", r) }) {
		if key, err := hex.DecodeString(field); err == nil && len(key) == 32 {
			d.Key = field
		}
	}
	if d.Key == "" {
		t.Fatal("no identity key in", out)
	}
	return d
}

// identity runs sfcd identity, which takes no node file.
func (d *Daemon) identity(s *Servers, verb, dir string) string {
	s.t.Helper()
	out, err := d.Server.Command(d.Binary, "identity", verb, dir).CombinedOutput()
	if err != nil {
		s.t.Fatalf("%s: sfcd identity %s: %v\n%s", d.Server.Name, verb, err, out)
	}
	return string(out)
}

// Must runs one sfcd subcommand to its end and returns its output.
func (d *Daemon) Must(s *Servers, args ...string) string {
	s.t.Helper()
	cmd := d.Server.Command(d.Binary, append([]string{"--config", d.Config}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("%s: sfcd %s: %v\n%s", d.Server.Name, args[0], err, out)
	}
	return string(out)
}

// Run starts the daemon and waits for its management socket.
func (d *Daemon) Run(s *Servers) {
	t := s.t
	t.Helper()
	d.cmd = d.Server.Command(d.Binary, "--config", d.Config, "run")
	d.cmd.Stdout, d.cmd.Stderr = &d.Log, &d.Log
	if err := d.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Stop)
	t.Cleanup(func() {
		if dir := os.Getenv("SFC_FIXTURE_LOGS"); dir != "" && t.Failed() {
			_ = os.WriteFile(filepath.Join(dir, d.Server.Name+"-"+filepath.Base(filepath.Dir(d.Config))+".log"), []byte(d.Log.text()), 0o600)
		}
	})
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if c, err := net.Dial("unix", d.Socket); err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) || s.ctx.Err() != nil {
			t.Fatalf("%s: sfcd did not start\n%s", d.Server.Name, d.Log.text())
		}
	}
	// The daemon's engine socket is under the server's own /run.
	d.Server.Engine.ConnectSFCD(fmt.Sprintf("/proc/%d/root%s", d.Server.holder.Process.Pid, sfcp.DefaultEngineSocket))
}

// Stop ends the daemon; containers on the machine keep running.
func (d *Daemon) Stop() {
	if d.cmd == nil {
		return
	}
	_ = d.cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _, _ = d.cmd.Process.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		_ = d.cmd.Process.Kill()
		<-done
	}
	d.cmd = nil
}

// CLI is sfcli of one build with its own home directory.
type CLI struct {
	s      *Servers
	Binary string
	home   string
}

// CLI prepares sfcli at binary with an empty home named line.
func (s *Servers) CLI(line, binary string) *CLI {
	s.t.Helper()
	home := filepath.Join(s.root, "home-"+line)
	if err := os.MkdirAll(home, 0o700); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "password"), []byte("fixture-wallet-password\n"), 0o600); err != nil {
		s.t.Fatal(err)
	}
	return &CLI{s: s, Binary: binary, home: home}
}

// Try runs sfcli and returns its standard output, or an error carrying its
// standard error.
func (c *CLI) Try(args ...string) (string, error) {
	cmd := exec.CommandContext(c.s.ctx, c.Binary, args...)
	cmd.Dir = c.home
	cmd.Env = []string{"HOME=" + c.home, "PATH=" + os.Getenv("PATH"), "SFC_NONINTERACTIVE=1", "SFC_WALLET_PASSWORD_FILE=" + filepath.Join(c.home, "password")}
	var out, errout strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errout
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("sfcli %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errout.String()))
	}
	return out.String(), nil
}

// Must is Try that fails the test.
func (c *CLI) Must(args ...string) string {
	c.s.t.Helper()
	out, err := c.Try(args...)
	if err != nil {
		c.s.t.Fatal(err)
	}
	return out
}
