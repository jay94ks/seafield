// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// An option where DIR goes is refused: `identity create --help` once made
// a directory named --help with a new key in it.
func TestIdentityCreateRefusesAnOption(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, arg := range []string{"--help", "-h"} {
		var out, diagnostic bytes.Buffer
		if code := run([]string{"identity", "create", arg}, &out, &diagnostic); code != 2 || !strings.Contains(diagnostic.String(), "usage: sfcli identity create DIR") {
			t.Fatal(arg, code, diagnostic.String())
		}
		if _, err := os.Stat(arg); !os.IsNotExist(err) {
			t.Fatal("directory made for", arg, err)
		}
	}
}
