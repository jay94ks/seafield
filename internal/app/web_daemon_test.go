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

	bolt "go.etcd.io/bbolt"
)

func writeWebData(t *testing.T, dir, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(filepath.Join(dir, "web.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte("b"))
		if err != nil {
			return err
		}
		return b.Put([]byte("k"), []byte(value))
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "s"), []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func readWebData(t *testing.T, dir string) string {
	t.Helper()
	db, err := bolt.Open(filepath.Join(dir, "web.db"), 0600, &bolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var out string
	_ = db.View(func(tx *bolt.Tx) error { out = string(tx.Bucket([]byte("b")).Get([]byte("k"))); return nil })
	sealed, err := os.ReadFile(filepath.Join(dir, "secrets", "s"))
	if err != nil || string(sealed) != out {
		t.Fatalf("%s: sealed folder %q does not match web.db %q: %v", dir, sealed, out, err)
	}
	return out
}

type webSides struct{ dir, container, daemon string }

func newWebSides(t *testing.T) webSides {
	root := t.TempDir()
	return webSides{dir: root, container: filepath.Join(root, "data"), daemon: filepath.Join(root, "sfwd")}
}

func (s webSides) toDaemon(at int) error {
	return switchWebData(s.dir, webSideDaemon, s.container, s.daemon, os.Getuid(), time.Unix(int64(at), 0))
}

func (s webSides) toContainer(at int) error {
	return switchWebData(s.dir, webSideContainer, s.daemon, s.container, os.Getuid(), time.Unix(int64(at), 0))
}

// Every switch takes the data of the side that just ran, also the second
// time, and keeps what the other side held (the last two).
func TestWebDataFollowsTheSideThatRan(t *testing.T) {
	if os.Getuid() == 0 {
		t.Log("running as root")
	}
	s := newWebSides(t)
	writeWebData(t, s.container, "1")
	steps := []struct {
		write, value string
		sw           func(int) error
		read         string
	}{
		{"", "", s.toDaemon, s.daemon},
		{s.daemon, "2", s.toContainer, s.container},
		{s.container, "3", s.toDaemon, s.daemon},
		{s.daemon, "4", s.toContainer, s.container},
		{s.container, "5", s.toDaemon, s.daemon},
		{s.daemon, "6", s.toContainer, s.container},
	}
	last := "1"
	for i, step := range steps {
		if step.write != "" {
			writeWebData(t, step.write, step.value)
			last = step.value
		}
		if err := step.sw(i); err != nil {
			t.Fatal(i, err)
		}
		// a second pass on the same side copies nothing
		if err := step.sw(100 + i); err != nil {
			t.Fatal(i, err)
		}
		if got := readWebData(t, step.read); got != last {
			t.Fatalf("step %d: %q, want %q", i, got, last)
		}
	}
	for _, dir := range []string{s.container, s.daemon} {
		for _, name := range []string{"web.db", "secrets"} {
			kept, err := filepath.Glob(filepath.Join(dir, name+webAsideMark+"*"))
			if err != nil || len(kept) > webDataKept {
				t.Fatal(dir, name, kept, err)
			}
		}
	}
}

func TestWebDataSwitchStoppedAtEachStep(t *testing.T) {
	for _, step := range []string{"staged", "aside", "copied"} {
		t.Run(step, func(t *testing.T) {
			s := newWebSides(t)
			writeWebData(t, s.container, "new")
			writeWebData(t, s.daemon, "old")
			stop := errors.New("stop")
			webSwitchStep = func(at string) error {
				if at == step {
					return stop
				}
				return nil
			}
			defer func() { webSwitchStep = func(string) error { return nil } }()
			if err := s.toDaemon(1); !errors.Is(err, stop) {
				t.Fatal(err)
			}
			if side, err := webSide(s.dir); err != nil || side != webSideContainer {
				t.Fatal("the marker moved before the switch finished", side, err)
			}
			webSwitchStep = func(string) error { return nil }
			if err := s.toDaemon(2); err != nil {
				t.Fatal(err)
			}
			if got := readWebData(t, s.daemon); got != "new" {
				t.Fatal(got)
			}
			if got := readWebData(t, s.container); got != "new" {
				t.Fatal("the source changed", got)
			}
		})
	}
}

// Nothing is copied while the old side still has web.db open, and links the
// web's user made are not followed.
func TestWebDataSwitchRefusals(t *testing.T) {
	s := newWebSides(t)
	writeWebData(t, s.container, "a")
	db, err := bolt.Open(filepath.Join(s.container, "web.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.toDaemon(1); err == nil || !strings.Contains(err.Error(), "still open") {
		t.Fatal("copied a file in use:", err)
	}
	db.Close()
	if err := os.Symlink("/etc/hostname", filepath.Join(s.container, "secrets", "link")); err != nil {
		t.Fatal(err)
	}
	if err := s.toDaemon(2); err == nil {
		t.Fatal("followed a link")
	}
	if side, _ := webSide(s.dir); side != webSideContainer {
		t.Fatal(side)
	}
}

func TestWebDaemonStop(t *testing.T) {
	root := t.TempDir()
	var calls []string
	d := webDaemon{runDir: root, systemctl: func(_ context.Context, verb string) error {
		calls = append(calls, verb)
		if verb == "is-active" {
			return errors.New("inactive")
		}
		return nil
	}}
	// a server that never ran the daemon calls nothing
	if err := d.stop(context.Background()); err != nil || len(calls) != 0 {
		t.Fatal(err, calls)
	}
	for _, p := range []string{d.env(), d.sealKey()} {
		if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.stop(context.Background()); err != nil || len(calls) != 1 || calls[0] != "stop" {
		t.Fatal(err, calls)
	}
	for _, p := range []string{d.env(), d.sealKey()} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatal(p, err)
		}
	}
}

// A restore that cannot be copied stops the switch before anything is
// renamed, however often it is tried.
func TestWebDataSwitchRestoreFails(t *testing.T) {
	s := newWebSides(t)
	writeWebData(t, s.container, "new")
	writeWebData(t, s.daemon, "old")
	aside := filepath.Join(s.daemon, "web.db"+webAsideMark+"19700101-000000.000000000")
	if err := os.WriteFile(aside, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(s.container, "web.db.restore"), 0700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		if err := s.toDaemon(i); err == nil {
			t.Fatal("switched without the restore")
		}
	}
	if got := readWebData(t, s.daemon); got != "old" {
		t.Fatal(got)
	}
	if raw, err := os.ReadFile(aside); err != nil || string(raw) != "first" {
		t.Fatal(string(raw), err)
	}
}
