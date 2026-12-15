// SPDX-License-Identifier: Apache-2.0

package nodedirs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestListNamesOnlyDirsSortedAndPaged(t *testing.T) {
	base := t.TempDir()
	for i := 0; i < PageSize+5; i++ {
		if err := os.Mkdir(filepath.Join(base, fmt.Sprintf("d%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(base, "afile"), []byte("x"), 0o600)
	_ = os.Symlink(base, filepath.Join(base, "alink"))
	p, err := List(base, "", nil)
	if err != nil || len(p.Dirs) != PageSize || p.Next != p.Dirs[PageSize-1].Name || p.Dirs[0].Name != "d000" {
		t.Fatalf("first page %v %+v", err, p)
	}
	q, err := List(base, p.Next, nil)
	if err != nil || len(q.Dirs) != 5 || q.Next != "" || q.Dirs[0].Name != fmt.Sprintf("d%03d", PageSize) {
		t.Fatalf("second page %v %+v", err, q)
	}
}

func TestListRefusesEscapesHiddenAndSymlinks(t *testing.T) {
	base := t.TempDir()
	hidden := filepath.Join(base, "state")
	_ = os.Mkdir(hidden, 0o755)
	_ = os.Mkdir(filepath.Join(base, "ok"), 0o755)
	_ = os.Symlink(base, filepath.Join(base, "link"))
	for _, bad := range []string{"", "rel", base + "/../x", base + "/", "/proc", "/proc/1", "/sys/kernel", "/dev", "/run/x", hidden, hidden + "/a"} {
		if _, err := List(bad, "", []string{hidden}); !errors.Is(err, ErrPath) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if _, err := List(filepath.Join(base, "link"), "", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("symlink followed: %v", err)
	}
	if _, err := List(filepath.Join(base, "missing"), "", nil); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing")
	}
	p, err := List(base, "", []string{hidden})
	if err != nil || len(p.Dirs) != 1 || p.Dirs[0].Name != "ok" {
		t.Fatalf("hidden/link listed: %v %+v", err, p)
	}
	if _, err := List(base, "a/b", nil); !errors.Is(err, ErrPath) {
		t.Fatal("cursor with slash")
	}
}

func TestListMarksMountedChild(t *testing.T) {
	p, err := List("/", "", nil)
	if err != nil {
		t.Skip(err)
	}
	for _, e := range p.Dirs {
		if e.Name == "proc" || e.Name == "sys" || e.Name == "dev" || e.Name == "run" {
			t.Fatalf("hidden tree listed: %s", e.Name)
		}
	}
}
