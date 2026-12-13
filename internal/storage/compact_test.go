// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// bloated builds a database whose live data is small but whose file is large
// with free pages, like fsm.db after a big restore.
func bloated(t *testing.T) (string, map[string][]byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fsm.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte{7}, 1<<20)
	w := map[string][]byte{}
	for i := 0; i < 20; i++ {
		w[fmt.Sprintf("row-%02d", i)] = big
	}
	if err = db.Write(w); err != nil {
		t.Fatal(err)
	}
	keep := map[string][]byte{"fsm": []byte(`{"RaftIndex":42}`), "row-00": []byte("small")}
	del := map[string][]byte{}
	for i := 1; i < 20; i++ {
		del[fmt.Sprintf("row-%02d", i)] = nil
	}
	for k, v := range keep {
		del[k] = v
	}
	if err = db.Write(del); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	return path, keep
}

func readAll(t *testing.T, path string) map[string][]byte {
	t.Helper()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m, err := db.Scan("")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCompactKeepsAllDataAndShrinks(t *testing.T) {
	path, keep := bloated(t)
	before, _ := os.Stat(path)
	r, err := Compact(path)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if after.Size() >= before.Size()/2 || r.Before != before.Size() || r.After != after.Size() {
		t.Fatalf("before %d after %d result %+v", before.Size(), after.Size(), r)
	}
	got := readAll(t, path)
	if len(got) != len(keep) {
		t.Fatalf("keys %d, want %d", len(got), len(keep))
	}
	for k, v := range keep {
		if !bytes.Equal(got[k], v) {
			t.Fatalf("%s changed", k)
		}
	}
	if _, err = os.Stat(path + ".compact"); err == nil {
		t.Fatal("temporary file left behind")
	}
}

func TestCompactCrashLeavesOriginalIntact(t *testing.T) {
	for _, step := range []string{"copied", "synced", "verified"} {
		path, keep := bloated(t)
		orig, _ := os.ReadFile(path)
		compactCrash = func(s string) error {
			if s == step {
				return errors.New("crash")
			}
			return nil
		}
		_, err := Compact(path)
		compactCrash = nil
		if err == nil {
			t.Fatalf("%s: no error", step)
		}
		now, _ := os.ReadFile(path)
		if !bytes.Equal(orig, now) {
			t.Fatalf("%s: the original changed", step)
		}
		if got := readAll(t, path); len(got) != len(keep) {
			t.Fatalf("%s: keys %d", step, len(got))
		}
	}
}

func TestCompactStaleTempFromEarlierCrashIsReplaced(t *testing.T) {
	path, keep := bloated(t)
	if err := os.WriteFile(path+".compact", []byte("garbage"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Compact(path); err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, path); len(got) != len(keep) {
		t.Fatalf("keys %d", len(got))
	}
}

func TestCompactIfNeededSkipsSmallOrFullFiles(t *testing.T) {
	path, _ := bloated(t)
	r, err := CompactIfNeeded(path) // far below CompactMinFileBytes
	if err != nil || r.Skipped == "" {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err = CompactIfNeeded(filepath.Join(t.TempDir(), "none.db")); err != nil || r.Skipped == "" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestVerifyCopyDetectsDifference(t *testing.T) {
	a, _ := bloated(t)
	b, _ := bloated(t)
	db, err := Open(b)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Write(map[string][]byte{"fsm": []byte(`{"RaftIndex":43}`)}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	src, err := bolt.Open(a, 0600, &bolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if _, err = verifyCopy(src, b); err == nil {
		t.Fatal("difference not detected")
	}
}
