// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStoppedListWriteTakeDrop(t *testing.T) {
	dir := t.TempDir()
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if ids, err := TakeStoppedList(dir); err != nil || ids != nil {
		t.Fatal("missing list", ids, err)
	}
	if err := WriteStoppedList(dir, []string{a, "not-an-id"}); err != nil {
		t.Fatal(err)
	}
	// A second engine-stop before the daemon read the first keeps both.
	if err := WriteStoppedList(dir, []string{b, a}); err != nil {
		t.Fatal(err)
	}
	ids, err := TakeStoppedList(dir)
	if err != nil || !slices.Equal(ids, []string{a, b}) {
		t.Fatal("list", ids, err)
	}
	if err = DropStoppedList(dir); err != nil {
		t.Fatal(err)
	}
	if ids, err = TakeStoppedList(dir); err != nil || ids != nil {
		t.Fatal("dropped list came back", ids, err)
	}
	if err = os.WriteFile(filepath.Join(dir, stoppedListFile), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = TakeStoppedList(dir); err == nil {
		t.Fatal("damaged list was trusted")
	}
	if err = WriteStoppedList(dir, []string{b}); err != nil {
		t.Fatal(err)
	}
	if ids, err = TakeStoppedList(dir); err != nil || !slices.Equal(ids, []string{b}) {
		t.Fatal("damaged list not replaced", ids, err)
	}
}
