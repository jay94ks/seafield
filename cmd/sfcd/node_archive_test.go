// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/bootstrap"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/nodearchive"
)

// dpkg-query also lists a removed package whose config is left ("rc"): only
// "ii" counts as installed, or the archive would look for a deb of it.
func TestParseInstalledKeepsOnlyInstalledPackages(t *testing.T) {
	got := parseInstalled("ii  sfcd 0.1.2.45\nrc  sfc-vpn 0.1.0\nii  sfcli 0.1.2.45\nun  other \n")
	if len(got) != 2 || got[0].Name != "sfcd" || got[1].Name != "sfcli" || got[0].Version != "0.1.2.45" {
		t.Fatalf("%+v", got)
	}
}

// The rollback keeps its own copy of the secret-input tmpfs path (the package
// does not import bootstrap); it must be the directory sfcd mounts.
func TestInputsMemoryPathIsTheOneSfcdMounts(t *testing.T) {
	if nodearchive.InputsMemoryDir != bootstrap.InputMemoryDir {
		t.Fatalf("%q != %q", nodearchive.InputsMemoryDir, bootstrap.InputMemoryDir)
	}
}

func TestUnitFragmentComesFromSystemdAndRefusesWhatItCannotName(t *testing.T) {
	var got []string
	p, err := unitFragment("sfcd-new.service", func(args ...string) (string, error) {
		got = args
		return "/etc/systemd/system/sfcd-new.service\n", nil
	})
	if err != nil || p != "/etc/systemd/system/sfcd-new.service" {
		t.Fatalf("%q %v", p, err)
	}
	if strings.Join(got, " ") != "show -p FragmentPath --value sfcd-new.service" {
		t.Fatalf("args %v", got)
	}
	for name, out := range map[string]string{"empty": "\n", "relative": "sfcd-new.service"} {
		if _, err := unitFragment("sfcd-new.service", func(...string) (string, error) { return out, nil }); err == nil {
			t.Fatalf("%s: a unit systemd has no file for was accepted", name)
		}
	}
	if _, err := unitFragment("x.service", func(...string) (string, error) { return "", errors.New("boom") }); err == nil {
		t.Fatal("a systemctl failure was swallowed")
	}
}

// The rollback's two calls are the engine's real record and list: what 0.2
// recorded as stopped for the cutover ends up in the file the old sfcd reads.
func TestEngineStopsCarryTheRecordedIDsToTheListSfcdReads(t *testing.T) {
	newDir, oldDir := t.TempDir(), t.TempDir()
	ids := []string{strings.Repeat("a", 64), strings.Repeat("b", 64)}
	for _, id := range ids {
		if err := engine.RecordCutoverStop(newDir, id, "workload/task/shop/web/web"); err != nil {
			t.Fatal(err)
		}
	}
	got, err := engineStops{}.Read(newDir)
	if err != nil || len(got) != 2 || got[0] != ids[0] || got[1] != ids[1] {
		t.Fatalf("%v %v", got, err)
	}
	if err := (engineStops{}).Write(oldDir, got); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(oldDir, "engine-stopped.json"))
	if err != nil || !strings.Contains(string(raw), ids[0]) || !strings.Contains(string(raw), ids[1]) {
		t.Fatalf("%s %v", raw, err)
	}
	// No record is no containers, not an error.
	if none, err := (engineStops{}).Read(t.TempDir()); err != nil || len(none) != 0 {
		t.Fatalf("%v %v", none, err)
	}
}
