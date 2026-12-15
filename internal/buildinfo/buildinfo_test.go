// SPDX-License-Identifier: Apache-2.0

package buildinfo

import (
	"fmt"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	defer func(old string) { build = old }(build)
	code := fmt.Sprintf("%d.%d", Major, Minor)
	for _, c := range []struct {
		build, want string
		release     bool
	}{
		{"", code + ".0-dev", false},
		{"0", code + ".0", true},
		{"17", code + ".17", true},
		{"017", code + ".0-dev", false},
		{"x", code + ".0-dev", false},
		{"-1", code + ".0-dev", false},
	} {
		build = c.build
		if got := Version(); got != c.want || Release() != c.release {
			t.Errorf("build %q: Version() = %q, Release() = %v", c.build, got, Release())
		}
	}
	if Code() != code {
		t.Fatalf("Code() = %q", Code())
	}
	build = "4"
	if line := Line("sfcd"); !strings.HasPrefix(line, "sfcd "+code+".4") {
		t.Fatalf("Line = %q", line)
	}
}

func TestVersionRevision(t *testing.T) {
	defer func(b, r string) { build, revision = b, r }(build, revision)
	code := fmt.Sprintf("%d.%d", Major, Minor)
	for _, c := range []struct{ build, revision, want string }{
		{"2", "28", code + ".2.28"},
		{"2", "0", code + ".2.0"},
		{"2", "", code + ".2"},
		{"2", "028", code + ".2"},
		{"2", "x", code + ".2"},
		{"", "28", code + ".0-dev"}, // a revision without a build is no release
	} {
		build, revision = c.build, c.revision
		if got := Version(); got != c.want {
			t.Errorf("build %q revision %q: Version() = %q, want %q", c.build, c.revision, got, c.want)
		}
	}
}
