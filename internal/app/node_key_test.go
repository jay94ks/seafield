// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"testing"
)

// The node writes one line under its name and never touches other lines.
func TestNodeKeyLineKeepsOtherLines(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".ssh", "authorized_keys")
	if err := writeNodeKeyLine(file, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("removal created the file")
	}
	line := "ssh-ed25519 AAAAkey1 seafield-node-key"
	if err := writeNodeKeyLine(file, line); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(filepath.Dir(file)); info.Mode().Perm() != 0o700 {
		t.Fatal("dir mode", info.Mode())
	}
	if err := os.WriteFile(file, []byte("ssh-rsa A user@x\n"+line+"\nssh-ed25519 B ops # seafield-node-key-like\nlast-no-newline"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeNodeKeyLine(file, "ssh-ed25519 AAAAkey2 seafield-node-key"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(file)
	want := "ssh-rsa A user@x\nssh-ed25519 B ops # seafield-node-key-like\nlast-no-newline\nssh-ed25519 AAAAkey2 seafield-node-key\n"
	if string(got) != want {
		t.Fatalf("got %q", got)
	}
	info, _ := os.Stat(file)
	before := info.ModTime()
	if err := writeNodeKeyLine(file, "ssh-ed25519 AAAAkey2 seafield-node-key"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(file); !info.ModTime().Equal(before) || info.Mode().Perm() != 0o600 {
		t.Fatal("rewrote an unchanged file or changed its mode")
	}
	if err := writeNodeKeyLine(file, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(file); string(got) != "ssh-rsa A user@x\nssh-ed25519 B ops # seafield-node-key-like\nlast-no-newline\n" {
		t.Fatalf("after removal %q", got)
	}
}
