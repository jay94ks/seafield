// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// An option where DIR goes is refused instead of becoming a directory.
func TestIdentityCommandsRefuseAnOption(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, verb := range []string{"create", "show"} {
		var out, diagnostic bytes.Buffer
		if code := run([]string{"identity", verb, "--help"}, &out, &diagnostic); code != 2 || !strings.Contains(diagnostic.String(), "usage: sfcd identity "+verb+" DIR") {
			t.Fatal(verb, code, diagnostic.String())
		}
	}
	if _, err := os.Stat("--help"); !os.IsNotExist(err) {
		t.Fatal("directory made", err)
	}
}
