// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/web/seal"
)

// A seal key path from node.yaml that is not there yet is made once, 0400,
// as a key sfc-web reads; an existing file is never replaced.
func TestEnsureSealKeyMakesItOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sfc", "web-seal.key")
	uid := uint32(os.Getuid())
	if err := ensureSealKey(path, uid); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o400 {
		t.Fatalf("stat = %v %v", st, err)
	}
	text, err := readSealKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seal.ParseKey(string(text)); err != nil {
		t.Fatalf("key %q: %v", text, err)
	}
	if err := ensureSealKey(path, uid); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(path)
	if string(again) != string(text) {
		t.Fatal("the key was replaced")
	}
	if _, err := os.Stat(path + ".new"); !os.IsNotExist(err) {
		t.Fatal("left the temporary file")
	}
}
