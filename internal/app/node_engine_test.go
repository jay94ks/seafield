// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/config"
)

// The screen says a restart is needed exactly when the daemon.json the engine
// started with is not what node.yaml would write now.
func TestAppliedEngineSaysWhenARestartIsNeeded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.json")
	old := config.Engine{Logs: config.EngineLogs{MaxSize: "32MiB"}}
	raw, err := config.RenderEngineDaemon(old, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	applied, restart, err := appliedEngine(path, old, false)
	if err != nil || restart || applied != engineSettings(old) {
		t.Fatalf("restart %v, applied %+v, set %+v", restart, applied, engineSettings(old))
	}
	applied, restart, err = appliedEngine(path, config.Engine{}, false)
	if err != nil || !restart || applied.LogSize != 32<<20 || engineSettings(config.Engine{}).LogSize != 64<<20 {
		t.Fatalf("restart %v, applied %+v", restart, applied)
	}
	if _, restart, err = appliedEngine(path+".gone", old, false); restart || err == nil {
		t.Fatal("a missing daemon.json is not reported as unknown")
	}
}

func TestOOMTimesAreBounded(t *testing.T) {
	var o oomTimes
	for n := 0; n <= maxOOMTimes; n++ {
		o.note(string(rune('a'+n%26))+filepath.Base(t.Name())+string(rune(n)), int64(n))
	}
	if len(o.at) > maxOOMTimes {
		t.Fatal(len(o.at))
	}
}

// The settings compared are those of node.yaml as it is now, not those sfcd
// started with: an edit asks for a restart, and after only the engine was
// restarted nothing does.
func TestEngineSettingsAreReadFromTheNodeFileNow(t *testing.T) {
	dir := t.TempDir()
	file, daemon := filepath.Join(dir, "node.yaml"), filepath.Join(dir, "daemon.json")
	write := func(extra string) config.Node {
		text := "version: 1\nid: n1\ndata: state\nlisten: '127.0.0.1:40001'\ncontainers: {enabled: false}\n" + extra
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := config.LoadNode(file)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	start := func(c config.Node) {
		raw, err := config.RenderEngineDaemon(c.Engine, false)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(daemon, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	started := write("")
	start(started)
	edited := write("engine: {logs: {size: 32MiB}}\n")
	wanted, err := wantedNode(file, started)
	if _, restart, derr := appliedEngine(daemon, wanted.Engine, false); err != nil || derr != nil || !restart {
		t.Fatalf("an edited file: %v %v restart %v", err, derr, restart)
	}
	start(edited) // only the engine restarted
	wanted, _ = wantedNode(file, started)
	if _, restart, _ := appliedEngine(daemon, wanted.Engine, false); restart {
		t.Fatal("asks for a restart after the engine was restarted")
	}
	if got, err := wantedNode(file+".gone", started); err == nil || engineSettings(got.Engine) != engineSettings(started.Engine) {
		t.Fatal("an unreadable file is not said")
	}
}
