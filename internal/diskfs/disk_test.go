// SPDX-License-Identifier: Apache-2.0

package diskfs

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/sfcimg"
)

func spec(t *testing.T, mode string, copies int, bytesPer uint64) Spec {
	s := Spec{Schema: 1, Bundle: "pool", ID: [16]byte{9}, Mode: mode}
	for c := 0; c < copies; c++ {
		dirA, dirB := filepath.Join(t.TempDir(), ".sfc-disks", "pool"), filepath.Join(t.TempDir(), ".sfc-disks", "pool")
		s.Copies = append(s.Copies, Layout([]Member{{Dir: dirA, Bytes: bytesPer, Disk: "sdb", Part: "sdb1"}, {Dir: dirB, Bytes: bytesPer, Disk: "sdc", Part: "sdc1"}}))
	}
	return s
}

func TestLinearSpansMembers(t *testing.T) {
	s := spec(t, "linear", 1, 3*sfcimg.RegionSize)
	if err := Create(s, true); err != nil {
		t.Fatal(err)
	}
	d, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	if d.Size() != 6*sfcimg.RegionSize {
		t.Fatal("size", d.Size())
	}
	data := bytes.Repeat([]byte{7}, 2*sfcimg.RegionSize)
	if _, err := d.WriteAt(data, 2*sfcimg.RegionSize); err != nil { // crosses the member boundary
		t.Fatal(err)
	}
	got := make([]byte, len(data))
	if _, err := d.ReadAt(got, 2*sfcimg.RegionSize); err != nil || !bytes.Equal(got, data) {
		t.Fatal("read", err)
	}
	if _, err := d.WriteAt([]byte{1}, int64(d.Size())); err == nil {
		t.Fatal("wrote past the end")
	}
	d.Close()
	// A linear bundle with a chunk gone does not open.
	os.Remove(filepath.Join(s.Copies[0][1].Dir, s.Copies[0][1].File))
	if _, err := Open(s); err == nil {
		t.Fatal("opened a linear bundle with a chunk missing")
	}
	if err := Remove(s); err != nil {
		t.Fatal(err)
	}
}

func TestMirrorDegradesAndResyncs(t *testing.T) {
	s := spec(t, "mirror", 2, 2*sfcimg.RegionSize)
	if err := Create(s, false); err != nil {
		t.Fatal(err)
	}
	// Copy 2 is gone while the bundle runs: writes go to copy 1 and are
	// marked for copy 2.
	gone := s.Copies[1][0]
	moved := filepath.Join(t.TempDir(), "kept")
	if err := os.Rename(filepath.Join(gone.Dir, gone.File), moved); err != nil {
		t.Fatal(err)
	}
	d, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	if st := d.Status(); st.State != "degraded" || st.Copies[1].State != "missing" {
		t.Fatalf("degraded %+v", st)
	}
	data := bytes.Repeat([]byte("mirror!!"), sfcimg.RegionSize/8)
	if _, err := d.WriteAt(data, sfcimg.RegionSize/2); err != nil {
		t.Fatal(err)
	}
	if err := d.Sync(); err != nil {
		t.Fatal(err)
	}
	d.Close()
	// It comes back: the missed regions are copied, then copy 2 alone
	// holds the data.
	if err := os.Rename(moved, filepath.Join(gone.Dir, gone.File)); err != nil {
		t.Fatal(err)
	}
	d, err = Open(s)
	if err != nil {
		t.Fatal(err)
	}
	if st := d.Status(); st.State != "syncing" || st.Copies[1].State != "syncing" {
		t.Fatalf("syncing %+v", st)
	}
	d.Resync(make(chan struct{}))
	if st := d.Status(); st.State != "ok" {
		t.Fatalf("after resync %+v", st)
	}
	d.Close()
	for _, c := range s.Copies[0] {
		os.Rename(filepath.Join(c.Dir, c.File), filepath.Join(c.Dir, c.File+".off"))
	}
	only := s
	d, err = Open(only)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	got := make([]byte, len(data))
	if _, err := d.ReadAt(got, sfcimg.RegionSize/2); err != nil || !bytes.Equal(got, data) {
		t.Fatal("copy 2 after resync", err)
	}
}

// A mirror member is swapped for a new partition while running: its new
// chunks are filled from the other copy, then hold the data alone.
func TestMirrorReplaceMember(t *testing.T) {
	s := spec(t, "mirror", 2, 2*sfcimg.RegionSize)
	if err := Create(s, true); err != nil {
		t.Fatal(err)
	}
	d, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	data := bytes.Repeat([]byte("replace!"), sfcimg.RegionSize/4) // 2 MiB
	if _, err := d.WriteAt(data, sfcimg.RegionSize); err != nil {
		t.Fatal(err)
	}
	next := s
	next.Copies = [][]ChunkSpec{append([]ChunkSpec(nil), s.Copies[0]...), append([]ChunkSpec(nil), s.Copies[1]...)}
	newDir := filepath.Join(t.TempDir(), ".sfc-disks", "pool")
	next.Copies[1][1].Dir, next.Copies[1][1].Part = newDir, "sdd1"
	if err := CreateSome(next, true, func(n int, c ChunkSpec) bool { return n == 1 && c.Dir == newDir }); err != nil {
		t.Fatal(err)
	}
	bad := next
	bad.Copies = [][]ChunkSpec{next.Copies[0], append([]ChunkSpec(nil), next.Copies[1]...)}
	bad.Copies[1][1].File = "999.sfcimg"
	if err := d.Replace(bad); err == nil {
		t.Fatal("layout change accepted")
	}
	if err := d.Replace(next); err != nil {
		t.Fatal(err)
	}
	if st := d.Status(); st.Copies[1].State != "syncing" {
		t.Fatalf("after replace %+v", st)
	}
	// Reads still come from copy 1 for the new member's range.
	got := make([]byte, len(data))
	if _, err := d.ReadAt(got, sfcimg.RegionSize); err != nil || !bytes.Equal(got, data) {
		t.Fatal("read while syncing", err)
	}
	d.Resync(make(chan struct{}))
	if st := d.Status(); st.State != "ok" {
		t.Fatalf("after resync %+v", st)
	}
	// Copy 2 alone (old member of copy 2 untouched, new one filled).
	only := Spec{Schema: 1, Bundle: "pool", ID: s.ID, Mode: "mirror", Copies: [][]ChunkSpec{next.Copies[1], next.Copies[1]}}
	d2, err := Open(only)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	clear(got)
	if _, err := d2.ReadAt(got, sfcimg.RegionSize); err != nil || !bytes.Equal(got, data) {
		t.Fatal("new member holds the data", err)
	}
}

// MarkFill makes a layout with a new, empty member safe to open: the new
// chunks read from the other copy until filled, even when the old layout
// ran (and rewrote the sync marks) in between and the marks were written
// again, as sfcd does for a Filling member before a start.
func TestMarkFillBeforeOpen(t *testing.T) {
	s := spec(t, "mirror", 2, 2*sfcimg.RegionSize)
	if err := Create(s, true); err != nil {
		t.Fatal(err)
	}
	next := s
	next.Copies = [][]ChunkSpec{s.Copies[0], append([]ChunkSpec(nil), s.Copies[1]...)}
	newDir := filepath.Join(t.TempDir(), ".sfc-disks", "pool")
	next.Copies[1][1].Dir = newDir
	if err := CreateSome(next, true, func(n int, c ChunkSpec) bool { return c.Dir == newDir }); err != nil {
		t.Fatal(err)
	}
	if err := MarkFill(next, 1, newDir); err != nil {
		t.Fatal(err)
	}
	// The old layout keeps running and writes into the new member's range.
	old, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("late"), sfcimg.RegionSize/4)
	if _, err := old.WriteAt(data, 3*sfcimg.RegionSize); err != nil {
		t.Fatal(err)
	}
	if err := old.saveDirty(); err != nil { // as a running server does
		t.Fatal(err)
	}
	old.Close()
	if err := MarkFill(next, 1, newDir); err != nil {
		t.Fatal(err)
	}
	d, err := Open(next)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if st := d.Status(); st.Copies[1].State != "syncing" || st.Spec != SpecDigest(next) || SpecDigest(next) == SpecDigest(s) {
		t.Fatalf("opened %+v", st)
	}
	got := make([]byte, len(data))
	if _, err := d.ReadAt(got, 3*sfcimg.RegionSize); err != nil || !bytes.Equal(got, data) {
		t.Fatal("read while filling", err)
	}
	d.Resync(make(chan struct{}))
	only := Spec{Schema: 1, Bundle: "pool", ID: s.ID, Mode: "mirror", Copies: [][]ChunkSpec{next.Copies[1], next.Copies[1]}}
	d2, err := Open(only)
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	clear(got)
	if _, err := d2.ReadAt(got, 3*sfcimg.RegionSize); err != nil || !bytes.Equal(got, data) {
		t.Fatal("filled member", err)
	}
}

// A member disk is pulled while the bundle runs and attached again: the
// running server opens its chunks again and fills the whole copy.
func TestMirrorRejoinWhileRunning(t *testing.T) {
	s := spec(t, "mirror", 2, 2*sfcimg.RegionSize)
	if err := Create(s, false); err != nil {
		t.Fatal(err)
	}
	gone := s.Copies[1][1]
	moved := filepath.Join(t.TempDir(), "kept")
	if err := os.Rename(filepath.Join(gone.Dir, gone.File), moved); err != nil {
		t.Fatal(err)
	}
	d, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if n, err := d.Rejoin(); n != 0 || err == nil {
		t.Fatal("rejoined a copy whose chunk is still gone", n, err)
	}
	data := bytes.Repeat([]byte("rejoin!!"), sfcimg.RegionSize/8)
	if _, err := d.WriteAt(data, 3*sfcimg.RegionSize); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, filepath.Join(gone.Dir, gone.File)); err != nil {
		t.Fatal(err)
	}
	if n, err := d.Rejoin(); n != 1 || err != nil {
		t.Fatal("rejoin", n, err)
	}
	if st := d.Status(); st.State != "syncing" || st.Copies[1].State != "syncing" || st.SyncPercent != 0 {
		t.Fatalf("whole copy marked %+v", st)
	}
	d.Resync(make(chan struct{}))
	if st := d.Status(); st.State != "ok" {
		t.Fatalf("after resync %+v", st)
	}
	// Copy 2 alone holds the data now.
	d.mu.Lock()
	d.copies[0].ok = false
	d.mu.Unlock()
	got := make([]byte, len(data))
	if _, err := d.ReadAt(got, 3*sfcimg.RegionSize); err != nil || !bytes.Equal(got, data) {
		t.Fatal("copy 2 after rejoin", err)
	}
}

// A grow copy filled by a resync stays sparse: zero regions the source
// never wrote are not written to it.
func TestResyncKeepsGrowSparse(t *testing.T) {
	s := spec(t, "mirror", 2, 4*sfcimg.RegionSize)
	if err := Create(s, true); err != nil {
		t.Fatal(err)
	}
	d, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.WriteAt(bytes.Repeat([]byte{5}, sfcimg.RegionSize), 2*sfcimg.RegionSize); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	for r := uint64(0); r*sfcimg.RegionSize < d.size; r++ {
		d.copies[1].dirty[r] = true
	}
	d.mu.Unlock()
	d.Resync(make(chan struct{}))
	alloc := uint64(0)
	for _, ch := range d.copies[1].chunks {
		alloc += ch.img.Allocated()
	}
	if alloc != sfcimg.RegionSize {
		t.Fatal("resync allocated", alloc)
	}
}

// A linear bundle takes a spec that only renames members, and refuses one
// that moves a chunk.
func TestLinearTakesRenamedMembers(t *testing.T) {
	s := spec(t, "linear", 1, 2*sfcimg.RegionSize)
	if err := Create(s, true); err != nil {
		t.Fatal(err)
	}
	d, err := Open(s)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	next := Spec{Schema: s.Schema, Bundle: s.Bundle, ID: s.ID, Mode: s.Mode, Copies: [][]ChunkSpec{append([]ChunkSpec(nil), s.Copies[0]...)}}
	next.Copies[0][0].Disk, next.Copies[0][0].Part = "sdx", "sdx1"
	if err := d.Replace(next); err != nil {
		t.Fatal("rename", err)
	}
	if st := d.Status(); st.Spec != SpecDigest(next) || st.Copies[0].Disks[0] != "sdx1" {
		t.Fatalf("status %+v", st)
	}
	moved := Spec{Schema: s.Schema, Bundle: s.Bundle, ID: s.ID, Mode: s.Mode, Copies: [][]ChunkSpec{append([]ChunkSpec(nil), next.Copies[0]...)}}
	moved.Copies[0][1].Dir = t.TempDir()
	if err := d.Replace(moved); err == nil {
		t.Fatal("moved a linear chunk")
	}
}
