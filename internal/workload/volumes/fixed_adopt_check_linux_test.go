// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// The node confirms only a directory that is really there, inside the root,
// without a link leaving it, and changes nothing while looking.
func TestAdoptCheckFixed(t *testing.T) {
	root := t.TempDir()
	if h, err := nodestorage.OpenDirectory(root); err != nil {
		t.Skip("the temp directory is not an openable storage root:", err)
	} else {
		_ = h.Close()
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	check := func(rootPath, path string) adopt.Check {
		c := AdoptCheckFixed("hdd", rootPath, path, adopt.Binding{Cluster: [32]byte{1}, ExportDigest: [32]byte{2}}, time.Unix(100, 0), key, [32]byte(pub))
		if err := adopt.Verify(c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	ok := check(root, filepath.Join(root, "db"))
	if ok.Verdict != adopt.VerdictOK || ok.Expect != adopt.FixedValue("hdd", root, filepath.Join(root, "db")) {
		t.Fatalf("%+v", ok)
	}
	for path, reason := range map[string]string{
		filepath.Join(root, "missing"): adopt.ReasonAbsent,
		filepath.Join(root, "link"):    adopt.ReasonMismatch,
		outside:                        adopt.ReasonMismatch,
	} {
		if c := check(root, path); c.Verdict != adopt.VerdictRefused || !strings.HasPrefix(c.Reason, reason) {
			t.Fatalf("%s: %s %q", path, c.Verdict, c.Reason)
		}
	}
	if c := check("", filepath.Join(root, "db")); c.Verdict != adopt.VerdictRefused {
		t.Fatalf("no root: %+v", c)
	}
	if _, err := os.Lstat(filepath.Join(root, "missing")); !os.IsNotExist(err) {
		t.Fatal("the check created the directory")
	}
}
