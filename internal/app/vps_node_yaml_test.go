// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/jay94ks/seafield/internal/config"
)

func TestVPSNodeYAMLWithAndWithoutEngine(t *testing.T) {
	for _, engine := range []bool{true, false} {
		var c config.Node
		if err := yaml.Unmarshal([]byte(vpsNodeYAML("edge-1", "203.0.113.9:7443", "7443", engine)), &c); err != nil {
			t.Fatal(err)
		}
		if c.Containers.Enabled != engine || c.Modules["workload"].Enabled != engine || c.Modules["network"].Enabled != engine || c.Modules["ingress"].Enabled != engine {
			t.Fatal(engine, c.Containers, c.Modules)
		}
	}
	// The script's text is the same function's, with shell variables.
	script := fmt.Sprintf(vpsInstallScript, "h.example", "edge-1")
	for _, engine := range []bool{true, false} {
		if !strings.Contains(script, vpsNodeYAML("$NAME", "$ENDPOINT", "${ENDPOINT##*:}", engine)) {
			t.Fatal("script has another node.yaml", engine)
		}
	}
	if setup, join := strings.Index(script, "systemctl start sfed"), strings.Index(script, "join --cluster"); setup < 0 || setup > join {
		t.Fatal("the engine starts after the join", setup, join)
	}
}

// The reference enrollment script (sfcd alone) writes the plain file.
func TestVPSEnrollReferenceNodeYAML(t *testing.T) {
	doc, err := os.ReadFile("../../docs/reference/vps-enroll.md")
	if err != nil {
		t.Fatal(err)
	}
	plain := vpsNodeYAML("$NAME", "$(h X-Sfc-Endpoint)", "$(h X-Sfc-Endpoint | sed 's/.*://')", false)
	if !strings.Contains(string(doc), "cat > /etc/sfc/node.yaml <<YAML\n"+plain+"YAML\n") {
		t.Fatal("docs/reference/vps-enroll.md writes another node.yaml")
	}
}

// vpsNodeSetup run against a root directory, with systemctl stubbed.
func TestVPSNodeSetup(t *testing.T) {
	engine, plain := vpsNodeYAML("edge-1", "203.0.113.9:7443", "7443", true), vpsNodeYAML("edge-1", "203.0.113.9:7443", "7443", false)
	for _, row := range []struct {
		name                   string
		unit, sfcdRuns, broken bool
		before, after          string
		why                    bool
	}{
		{name: "no engine", after: plain},
		{name: "engine", unit: true, after: engine},
		{name: "engine does not start", unit: true, broken: true, after: plain, why: true},
		{name: "retry", unit: true, before: engine, after: engine},
		{name: "retry after the engine failed", unit: true, before: plain, after: engine},
		{name: "older script's file", unit: true, before: strings.Replace(plain, "name: ", "id: ", 1), after: engine},
		{name: "admin's file", unit: true, before: plain + "logs: {}\n", after: plain + "logs: {}\n"},
		{name: "admin's file, engine does not start", unit: true, broken: true, before: engine + "logs: {}\n", after: engine + "logs: {}\n", why: true},
		{name: "sfcd runs", unit: true, sfcdRuns: true, before: plain, after: plain},
	} {
		root, bin := t.TempDir(), t.TempDir()
		write := func(path, body string, mode os.FileMode) {
			t.Helper()
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), mode); err != nil {
				t.Fatal(err)
			}
		}
		if row.unit {
			write(root+vpsEngineUnit, "", 0o644)
		}
		if row.before != "" {
			write(root+"/etc/sfc/node.yaml", row.before, 0o644)
		}
		active, start := "exit 3", "exit 0"
		if row.sfcdRuns {
			active = "exit 0"
		}
		if row.broken {
			start = "exit 1"
		}
		write(bin+"/systemctl", "#!/bin/sh\ncase \"$*\" in\n'is-active -q sfcd') "+active+" ;;\n'start sfed'|'is-active -q sfed') "+start+" ;;\nesac\n", 0o755)
		write(bin+"/journalctl", "#!/bin/sh\necho 'runc is missing'\n", 0o755)
		cmd := exec.Command("sh", "-c", "set -eu\n"+vpsNodeSetup(root, "'YAML'", "edge-1", "203.0.113.9:7443", "7443")+`printf %s "$why"`)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", row.name, err, out)
		}
		got, err := os.ReadFile(root + "/etc/sfc/node.yaml")
		if err != nil || string(got) != row.after {
			t.Fatalf("%s: %v:\n%s", row.name, err, got)
		}
		if (strings.TrimSpace(string(out)) == "runc is missing") != row.why {
			t.Fatalf("%s: why %q", row.name, out)
		}
	}
}
