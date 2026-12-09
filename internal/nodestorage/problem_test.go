// SPDX-License-Identifier: Apache-2.0

package nodestorage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestProblemCode(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	open := func(p string) error {
		h, err := OpenDirectory(p)
		if err == nil {
			_ = h.Close()
		}
		return err
	}
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"missing", open(filepath.Join(dir, "nope")), ProblemPathMissing},
		{"file", open(file), ProblemNotDirectory},
		{"symlink", open(link), ProblemSymlink},
		{"unsupported", fmt.Errorf("root: %w", ErrUnsupported), ProblemUnsupported},
		{"changed", errors.Join(ErrStorage, errors.New("x")), ProblemChanged},
		{"other", errors.New("boom"), ProblemCheckFailed},
	} {
		if got := ProblemCode(tc.err); got != tc.want {
			t.Errorf("%s: %v → %q, want %q", tc.name, tc.err, got, tc.want)
		}
	}
}
