// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/identity"
)

func compatNode(t *testing.T) (config.Node, Record) {
	t.Helper()
	root := t.TempDir()
	c := config.Node{Version: 1, Common: config.Common{}, Modules: map[string]config.Module{}}
	c.Node.Name = "node-a"
	c.Node.Listen = "192.0.2.10:7946"
	c.Node.StateDir = filepath.Join(root, "state")
	c.Node.IdentityDir = filepath.Join(root, "identity")
	admin, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(admin.Private)
	r, err := PrepareInit(c, admin.Public, "init-a")
	if err != nil {
		t.Fatal(err)
	}
	return c, r
}

// resign stores r signed by the installation's own identity, as another build
// would have written it.
func resign(t *testing.T, c config.Node, r Record) {
	t.Helper()
	self, err := identity.Load(IdentityPath(c, r))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(self.Private)
	r.Signature = ed25519.Sign(self.Private, signingBytes(r))
	if err = write(c.Node.StateDir, r); err != nil {
		t.Fatal(err)
	}
}

// A new installation stores this build's app/compat version and starts on it;
// state of another version is refused with one fixed text naming both.
func TestStartRefusesStateOfAnotherCompatVersion(t *testing.T) {
	c, r := compatNode(t)
	if r.CompatVersion() != buildinfo.AppCompat() {
		t.Fatalf("a new installation stores v%d, this build is v%d", r.CompatVersion(), buildinfo.AppCompat())
	}
	if got, err := Read(c); err != nil || got.CompatVersion() != buildinfo.AppCompat() {
		t.Fatal("own version is refused", err)
	}

	r.Compat = 0 // 0.1.x data: the field is absent
	resign(t, c, r)
	_, err := Read(c)
	var ce *CompatError
	if !errors.As(err, &ce) || ce.Stored != 1 || ce.Build != buildinfo.AppCompat() || !errors.Is(err, ErrInstallation) {
		t.Fatalf("v1 state under this build: %v", err)
	}
	for _, want := range []string{"app/compat v1", "app/compat v2", "export", "re-register"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q does not say %q", err, want)
		}
	}

	r.Compat = buildinfo.AppCompat() + 1 // state of a newer build
	resign(t, c, r)
	if _, err = Read(c); !errors.As(err, &ce) || ce.Stored != buildinfo.AppCompat()+1 {
		t.Fatalf("newer state under this build: %v", err)
	}
}

// v1 is stored as absent: an explicit 1 is not a valid record.
func TestCompatOneIsStoredAsAbsent(t *testing.T) {
	_, r := compatNode(t)
	r.Compat = 1
	if r.Validate() == nil {
		t.Fatal("an explicit v1 validates")
	}
	r.Compat = 0
	if r.CompatVersion() != 1 {
		t.Fatal("absent is v1")
	}
}

// A rewrite of the record (set-listen) keeps the version it read.
func TestCompatSurvivesRecordRewrites(t *testing.T) {
	c, _ := compatNode(t)
	moved := c
	moved.Node.Listen = "192.0.2.20:7946"
	if _, err := SetListen(moved); err != nil {
		t.Fatal(err)
	}
	r, err := Read(moved)
	if err != nil || r.CompatVersion() != buildinfo.AppCompat() {
		t.Fatal("set-listen lost the compat version", err)
	}
}

// A restore takes the backup's app/compat version from the build that made
// it: a backup of another version, or of an unknown build, is refused and
// nothing is written.
func TestRestoreRefusesABackupOfAnotherCompatVersion(t *testing.T) {
	root := t.TempDir()
	c := config.Node{Version: 1, Common: config.Common{}, Modules: map[string]config.Module{}}
	c.Node.Name = "node-a"
	c.Node.Listen = "192.0.2.10:7946"
	c.Node.StateDir = filepath.Join(root, "state")
	c.Node.IdentityDir = filepath.Join(root, "identity")
	one := [32]byte{1}
	p := Policy{Cluster: one, Admin: one, TrustRoot: one}
	for version, stored := range map[string]uint16{"0.1.0-dev": 1, "0.1.2.45": 1, "": 0, "garbage": 0, "9.9.0": 0} {
		p.Version = version
		_, err := PrepareRestore(c, p, "restore-1")
		var ce *CompatError
		if !errors.As(err, &ce) || ce.Stored != stored || ce.Build != buildinfo.AppCompat() || !errors.Is(err, ErrInstallation) {
			t.Fatalf("backup of %q: %v", version, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(c.Node.StateDir, filename)); err == nil {
		t.Fatal("a refused restore wrote an installation record")
	}
}
