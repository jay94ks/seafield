// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A second account is added at the book's revision, not at the root
// object's Raft revision (lab R1: every second add was "revision differs").
func TestProviderAccountAddTwice(t *testing.T) {
	f := newCLIFixture(t)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("api-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.run(0, "provider", "account", "add", "hs", "--vendor", "hostinger", "--features", "dns", "--secret-file", token)
	f.run(0, "provider", "account", "add", "le", "--vendor", "letsencrypt-staging", "--features", "acme", "--email", "ops@example.com", "--agree-tos")
	out := f.run(0, "provider", "account", "list")
	if !strings.Contains(out, "hs") || !strings.Contains(out, "le") {
		t.Fatal(out)
	}
}
