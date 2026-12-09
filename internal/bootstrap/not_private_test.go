// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A state root open to others is refused with the path, its mode and the fix.
func TestNotPrivateSaysWhy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sfc")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if private(info, true) {
		t.Fatal("0755 is private")
	}
	got := notPrivate(dir, info)
	if !errors.Is(got, ErrInstallation) || !strings.Contains(got.Error(), dir) || !strings.Contains(got.Error(), "0755") || !strings.Contains(got.Error(), "chmod 700") {
		t.Fatal(got)
	}
}
