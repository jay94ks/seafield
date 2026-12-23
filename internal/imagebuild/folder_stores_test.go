// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"context"
	"errors"
	"testing"
)

func scanned(t *testing.T, files map[string]string) *Folder {
	t.Helper()
	dir := t.TempDir()
	files["Dockerfile"] = "FROM scratch\n"
	writeTree(t, dir, files)
	f, err := ScanFolder(context.Background(), dir, "Dockerfile", folderLimit)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

var bases = map[*FolderStores]string{}

func testBase(s *FolderStores) string { return bases[s] }

// keep sends f into the tenant's store of repository and reports the content
// bytes asked for and the stores removed.
func keep(t *testing.T, s *FolderStores, tenant, repository string, f *Folder, limit int64) (int64, int) {
	t.Helper()
	r, err := s.Receive("root", testBase(s), tenant, repository, f.List, folderLimit, limit)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var asked int64
	for _, n := range r.Needs() {
		asked += n.Size - n.Offset
	}
	if err := f.Pieces(r.Needs(), r.Piece); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(); err != nil {
		t.Fatal(err)
	}
	return asked, r.Removed
}

func TestFolderStoresKeepTheTenantWithinItsLimit(t *testing.T) {
	s := NewFolderStores()
	base := t.TempDir()
	bases[s] = base
	a := scanned(t, map[string]string{"a": random(4000)})
	b := scanned(t, map[string]string{"b": random(5000)})
	const limit = 10000
	keep(t, s, "shop", "shop/a", a, limit)
	if asked, removed := keep(t, s, "shop", "shop/b", b, limit); removed != 0 || asked == 0 {
		t.Fatalf("both fit: asked %d removed %d", asked, removed)
	}
	// Another tenant's room is its own.
	if _, removed := keep(t, s, "other", "shop/a", a, limit); removed != 0 {
		t.Fatalf("another tenant removed %d", removed)
	}
	c := scanned(t, map[string]string{"c": random(3000)})
	if _, removed := keep(t, s, "shop", "shop/c", c, limit); removed != 1 {
		t.Fatalf("removed %d stores, want the oldest one", removed)
	}
	if asked, _ := keep(t, s, "shop", "shop/b", b, limit); asked != 0 {
		t.Fatalf("the newer store was removed: asked %d", asked)
	}
	if asked, _ := keep(t, s, "shop", "shop/a", a, limit); asked == 0 {
		t.Fatal("the oldest store was kept")
	}
}

func TestFolderStoresReplaceTheirOwnFolderToFit(t *testing.T) {
	s := NewFolderStores()
	base := t.TempDir()
	bases[s] = base
	keep(t, s, "shop", "shop/a", scanned(t, map[string]string{"a": random(6000)}), 8000)
	next := scanned(t, map[string]string{"a": random(7000)})
	if _, removed := keep(t, s, "shop", "shop/a", next, 8000); removed != 1 {
		t.Fatalf("removed %d, want the old folder", removed)
	}
}

func TestFolderStoresRefusals(t *testing.T) {
	s := NewFolderStores()
	base := t.TempDir()
	bases[s] = base
	big := scanned(t, map[string]string{"a": random(9000)})
	if _, err := s.Receive("root", base, "shop", "shop/a", big.List, folderLimit, 8000); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the tenant's limit: %v", err)
	}
	f := scanned(t, map[string]string{"a": random(5000)})
	running, err := s.Receive("root", base, "shop", "shop/a", f.List, folderLimit, 8000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Receive("root", base, "shop", "shop/a", f.List, folderLimit, 8000); !errors.Is(err, ErrFolderBusy) {
		t.Fatalf("same store twice: %v", err)
	}
	if _, err := s.Receive("root", base, "shop", "shop/b", f.List, folderLimit, 8000); !errors.Is(err, ErrFolderBusy) {
		t.Fatalf("room taken by a running transfer: %v", err)
	}
	running.Close()
	running.Close()
	keep(t, s, "shop", "shop/b", f, 8000)
}
