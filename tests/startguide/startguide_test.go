// SPDX-License-Identifier: Apache-2.0

// Package startguide runs the commands of docs/start/cluster.md against real
// sfcd and sfcli binaries, so that the guide fails the build when it stops
// matching the product.
//
// A code block is run when the line above it is "<!-- test: NODE ... -->":
//
//	NODE                      run the commands on NODE, one by one
//	NODE write=PATH           write the block to PATH on NODE
//	NODE start                start NODE's daemon instead of the block
//	NODE capture=NAME         keep the output as <NAME>
//	NODE capture=field:NAME   keep a field of the JSON output as <NAME>
//	NODE copy=SRC:DST         copy SRC to DST on NODE instead of the block
//
// All nodes run on this machine: each gets its own directories, socket and
// port in place of the paths and addresses of the guide.
package startguide

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const guide = "../../docs/start/cluster.md"

type block struct {
	line       int
	node, body string
	options    []string
}

func blocks(t *testing.T) []block {
	t.Helper()
	data, err := os.ReadFile(guide)
	if err != nil {
		t.Fatal(err)
	}
	var out []block
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		marker, ok := strings.CutPrefix(strings.TrimSpace(lines[i]), "<!-- test: ")
		if !ok {
			continue
		}
		fields := strings.Fields(strings.TrimSuffix(marker, "-->"))
		if len(fields) == 0 || i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "```") {
			t.Fatalf("%s:%d: a test marker needs a node and a code block on the next line", guide, i+1)
		}
		b := block{line: i + 1, node: fields[0], options: fields[1:]}
		for i += 2; i < len(lines) && lines[i] != "```"; i++ {
			b.body += lines[i] + "\n"
		}
		out = append(out, b)
	}
	if len(out) == 0 {
		t.Fatalf("%s has no test blocks", guide)
	}
	return out
}

func freeAddress(t *testing.T) string {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().String()
}

func TestStartGuide(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real daemons")
	}
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("sfcd needs Linux and root")
	}
	// A short directory: Unix socket paths are limited to about 100 bytes.
	root, err := os.MkdirTemp("", "sg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })

	bin := filepath.Join(root, "bin") + "/"
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/sfcli", "../../cmd/sfcd").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	if err := os.Mkdir(filepath.Join(root, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	password := filepath.Join(root, "password")
	if err := os.WriteFile(password, []byte("start guide test password\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"HOME="+filepath.Join(root, "home"),
		"PATH="+bin+":"+os.Getenv("PATH"),
		"SFC_NONINTERACTIVE=1",
		"SFC_WALLET_PASSWORD_FILE="+password)

	addresses := map[string]string{"192.0.2.11:7443": freeAddress(t), "192.0.2.12:7443": freeAddress(t)}
	values := map[string]string{}
	onNode := func(node, text string) string {
		dir := filepath.Join(root, node)
		pairs := []string{"/etc/sfc", dir + "/etc", "/var/lib/sfc", dir + "/lib", "/run/sfcdp.sock", dir + ".sock"}
		for from, to := range addresses {
			pairs = append(pairs, from, to)
		}
		for name, value := range values {
			pairs = append(pairs, "<"+name+">", value)
		}
		return strings.NewReplacer(pairs...).Replace(text)
	}

	for _, b := range blocks(t) {
		if err := os.MkdirAll(filepath.Join(root, b.node, "etc"), 0o700); err != nil {
			t.Fatal(err)
		}
		option, argument := "", ""
		if len(b.options) > 0 {
			option, argument, _ = strings.Cut(b.options[0], "=")
		}
		switch option {
		case "write":
			if err := os.WriteFile(onNode(b.node, argument), []byte(onNode(b.node, b.body)), 0o600); err != nil {
				t.Fatalf("line %d: %v", b.line, err)
			}
		case "copy":
			from, to, _ := strings.Cut(argument, ":")
			data, err := os.ReadFile(filepath.Join(root, from))
			if err == nil {
				err = os.WriteFile(onNode(b.node, to), data, 0o600)
			}
			if err != nil {
				t.Fatalf("line %d: %v", b.line, err)
			}
		case "start":
			log, err := os.Create(filepath.Join(root, b.node+".log"))
			if err != nil {
				t.Fatal(err)
			}
			daemon := exec.Command(bin+"sfcd", "--config", onNode(b.node, "/etc/sfc/node.yaml"), "-engine-socket", filepath.Join(root, b.node+".engine"), "run")
			daemon.Stdout, daemon.Stderr = log, log
			if err := daemon.Start(); err != nil {
				t.Fatalf("line %d: %v", b.line, err)
			}
			t.Cleanup(func() {
				daemon.Process.Kill()
				daemon.Wait()
				if t.Failed() {
					data, _ := os.ReadFile(log.Name())
					t.Logf("%s:\n%s", log.Name(), data[max(0, len(data)-4000):])
				}
				log.Close()
			})
		default:
			var output bytes.Buffer
			for _, command := range strings.Split(strings.ReplaceAll(b.body, "\\\n", " "), "\n") {
				command = strings.TrimSpace(command)
				if command == "" || strings.HasPrefix(command, "#") {
					continue
				}
				output.Write(run(t, root, env, b.line, onNode(b.node, confirmed(command))))
			}
			if option != "capture" {
				continue
			}
			field, name, isField := strings.Cut(argument, ":")
			if !isField {
				values[argument] = strings.TrimSpace(output.String())
				continue
			}
			for _, pair := range b.options {
				field, name, _ = strings.Cut(strings.TrimPrefix(pair, "capture="), ":")
				var result map[string]any
				if err := json.Unmarshal(output.Bytes(), &result); err != nil {
					t.Fatalf("line %d: %v\n%s", b.line, err, output.Bytes())
				}
				value, ok := result[field].(string)
				if !ok {
					t.Fatalf("line %d: the output has no %q\n%s", b.line, field, output.Bytes())
				}
				values[name] = value
			}
		}
	}
}

// confirmed answers the question a node change asks on a terminal.
func confirmed(command string) string {
	for _, verb := range []string{"add", "promote", "cordon", "drain", "remove"} {
		if strings.HasPrefix(command, "sfcli node "+verb+" ") {
			return command + " -y"
		}
	}
	return command
}

// run repeats a failing command for a while: a daemon that just started, or a
// cluster electing a leader, refuses requests for a moment.
func run(t *testing.T, dir string, env []string, line int, command string) []byte {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for {
		var stdout, stderr bytes.Buffer
		c := exec.Command("sh", "-c", "umask 077; "+command)
		c.Dir, c.Env, c.Stdout, c.Stderr = dir, env, &stdout, &stderr
		err := c.Run()
		if err == nil {
			return stdout.Bytes()
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s line %d: %s: %v\n%s%s", guide, line, command, err, stdout.Bytes(), stderr.Bytes())
		}
		time.Sleep(time.Second)
	}
}
