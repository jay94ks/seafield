// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/nodedirs"
)

// A listing answers with a page or a bare code, never host error text, and
// never enters the state directory.
func TestListNodeDirsAnswersCodesAndHidesTheStateDirectory(t *testing.T) {
	base := t.TempDir()
	state := filepath.Join(base, "sfc")
	for _, d := range []string{state, filepath.Join(base, "data")} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := &Runtime{stateDir: state}
	got := r.listNodeDirs(nodedirs.Request{Schema: 1, Path: base})
	if got.Code != "" || len(got.Page.Dirs) != 1 || got.Page.Dirs[0].Name != "data" {
		t.Fatalf("listing %+v", got)
	}
	for path, want := range map[string]string{
		state:                          nodedirs.CodeInvalid,
		filepath.Join(state, "x"):      nodedirs.CodeInvalid,
		"/proc":                        nodedirs.CodeInvalid,
		filepath.Join(base, "missing"): nodedirs.CodeNotFound,
	} {
		if got := r.listNodeDirs(nodedirs.Request{Schema: 1, Path: path}); got.Code != want || len(got.Page.Dirs) != 0 {
			t.Fatalf("%s: %+v", path, got)
		}
	}
}
