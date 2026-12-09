// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The defaults are the node package's sample daemon.json.
func TestRenderDefaultsMatchThePackagedSample(t *testing.T) {
	got, err := RenderEngineDaemon(Engine{}, false)
	if err != nil {
		t.Fatal(err)
	}
	sample, err := os.ReadFile("../../seafield/packaging/daemon.json")
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if json.Unmarshal(got, &a) != nil || json.Unmarshal(sample, &b) != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("rendered defaults differ from seafield/packaging/daemon.json:\n%s", got)
	}
}

func TestRenderTakesTheServersEngineSection(t *testing.T) {
	off := false
	got, err := RenderEngineDaemon(Engine{Build: &off, Logs: EngineLogs{NotifyQuiet: "50ms", NotifyMaxWait: "1m", MaxSize: "1GiB"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	var d engineDaemon
	if err = json.Unmarshal(got, &d); err != nil {
		t.Fatal(err)
	}
	if d.Features["buildkit"] || d.LogOpts != (engineLogOpts{CacheDisabled: "true", NotifyQuiet: "50ms", NotifyMaxWait: "1m0s", MaxSize: "1048576k"}) {
		t.Fatal(string(got))
	}
	for _, bad := range []EngineLogs{{NotifyQuiet: "5ms"}, {NotifyQuiet: "11s"}, {NotifyQuiet: "2s", NotifyMaxWait: "1s"}, {NotifyMaxWait: "61s"}, {MaxSize: "255KiB"}, {MaxSize: "5GiB"}, {MaxSize: "64MB"}, {NotifyQuiet: "soon"}} {
		if _, err := RenderEngineDaemon(Engine{Logs: bad}, false); err == nil {
			t.Error("accepted", bad)
		}
	}
}

// WriteEngineDaemon replaces the file only when it changes.
func TestWriteReportsAChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.json")
	if changed, err := WriteEngineDaemon(path, Engine{}, false); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if changed, err := WriteEngineDaemon(path, Engine{}, false); err != nil || changed {
		t.Fatal("rewrote the same file", changed, err)
	}
	off := false
	if changed, err := WriteEngineDaemon(path, Engine{Build: &off}, false); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatal(info, err)
	}
	if _, err := WriteEngineDaemon("daemon.json", Engine{}, false); err == nil {
		t.Fatal("relative path")
	}
}

// The root key appears only when node.yaml allows root containers, so an
// older sfed that does not know it still starts on servers that do not.
func TestRenderWritesTheRootKeyOnlyWhenAllowed(t *testing.T) {
	for _, root := range []bool{false, true} {
		got, err := RenderEngineDaemon(Engine{}, root)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err = json.Unmarshal(got, &m); err != nil {
			t.Fatal(err)
		}
		v, ok := m["seafield-root-containers"]
		want := root && engineKnowsRootKey
		if ok != want || (want && v != true) {
			t.Fatalf("root %t: %s", root, got)
		}
	}
	path := filepath.Join(t.TempDir(), "daemon.json")
	if _, err := WriteEngineDaemon(path, Engine{}, false); err != nil {
		t.Fatal(err)
	}
	if changed, err := WriteEngineDaemon(path, Engine{}, true); err != nil || changed != engineKnowsRootKey {
		t.Fatal("allowing root rewrites daemon.json only once sfed knows the key", changed, err)
	}
}
