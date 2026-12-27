// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/nodeengine"
)

func TestWriteEngineSettingsKeepsTheFileAndRefuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "node.yaml")
	body := "# keep\nversion: 1\nname: a\ndata: " + filepath.Join(dir, "data") + "\nlisten: 192.0.2.1:7000\n"
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadNode(path); err != nil {
		t.Skip("the test node.yaml does not load: " + err.Error())
	}
	off, size, bad := false, "32MiB", "1h"
	digest := fileDigest(path)
	refused := func(digest string, c config.EngineChange, want string) {
		t.Helper()
		if _, code, err := writeEngineSettings(path, digest, c); code != want {
			t.Fatalf("code %q (%v), want %q", code, err, want)
		}
		if raw, _ := os.ReadFile(path); string(raw) != body {
			t.Fatal("a refused change wrote the file", string(raw))
		}
	}
	refused(strings.Repeat("0", 64), config.EngineChange{Build: &off}, nodeengine.CodeFileChanged)
	refused(digest, config.EngineChange{Quiet: &bad}, nodeengine.CodeValue)
	if _, code, err := writeEngineSettings(path, digest, config.EngineChange{Build: &off, Size: &size}); code != "" {
		t.Fatal(code, err)
	}
	raw, _ := os.ReadFile(path)
	if want := body + "engine:\n  build: false\n  logs:\n    size: 32MiB\n"; string(raw) != want {
		t.Fatalf("%q", raw)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Fatal("mode", info.Mode())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".node-*")); len(left) != 0 {
		t.Fatal("temporary files left", left)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, code, _ := writeEngineSettings(link, fileDigest(link), config.EngineChange{Build: &off}); code != nodeengine.CodeFileLink {
		t.Fatal("a symbolic link was edited", code)
	}
}

func TestEngineRestartIsOneAtATime(t *testing.T) {
	r := &Runtime{ctx: context.Background()}
	release := make(chan error)
	r.engineRestarts.run = func(context.Context) error { return <-release }
	if code, _ := r.restartEngine("admin"); code != "" {
		t.Fatal(code)
	}
	if code, _ := r.restartEngine("admin"); code != nodeengine.CodeBusy {
		t.Fatal("a second restart was taken", code)
	}
	release <- errors.New("unit failed: bad daemon.json")
	wait := func() {
		for range 1000 {
			r.engineRestarts.mu.Lock()
			running := r.engineRestarts.running
			r.engineRestarts.mu.Unlock()
			if !running {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("restart did not end")
	}
	wait()
	status := r.changeNodeEngine(context.Background(), access.Session{User: "admin"}, nodeengine.Change{Node: "n", Action: nodeengine.ActionStatus})
	if status.Code != nodeengine.CodeRestartFailed || !strings.Contains(status.Reason, "bad daemon.json") {
		t.Fatalf("%+v", status)
	}
	if code, _ := r.restartEngine("admin"); code != "" {
		t.Fatal(code)
	}
	release <- nil
	wait()
	if status = r.changeNodeEngine(context.Background(), access.Session{User: "admin"}, nodeengine.Change{Node: "n", Action: nodeengine.ActionStatus}); status.Code != "" || status.Restarting {
		t.Fatalf("%+v", status)
	}
	r.wg.Wait()
}

// The same signed restart request is taken once, and only near its time.
func TestEngineRestartRequestIsTakenOnce(t *testing.T) {
	var s engineRestart
	now := time.Now()
	asked := now.UnixMilli()
	for _, c := range []struct {
		asked int64
		now   time.Time
		code  string
	}{
		{asked, now, ""},
		{asked, now, nodeengine.CodeUsed},
		{asked - 1, now, nodeengine.CodeUsed},
		{asked + 1, now.Add(2 * time.Minute), nodeengine.CodeClock},
		{now.Add(2 * time.Minute).UnixMilli(), now, nodeengine.CodeClock},
		{asked + 1, now, ""},
	} {
		if code, _ := s.take("admin", c.asked, c.now); code != c.code {
			t.Fatal(c.asked-asked, c.now.Sub(now), code, c.code)
		}
	}
}
