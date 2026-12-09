// SPDX-License-Identifier: Apache-2.0

package buildinfo

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestOwnListSorted keeps Own one name per line in name order, so two PRs
// that each add a feature touch different lines.
func TestOwnListSorted(t *testing.T) {
	src, err := os.ReadFile("features.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)var Own = mustFeatures\(\n(.*?)\)\n`).FindSubmatch(src)
	if m == nil {
		t.Fatal("Own is not written one name per line")
	}
	var names []string
	for _, line := range strings.Split(strings.TrimRight(string(m[1]), "\n"), "\n") {
		name, ok := strings.CutSuffix(strings.TrimPrefix(line, "\t"), ",")
		if !ok || strings.ContainsAny(name, " ,\t") {
			t.Fatalf("Own line %q is not one name with a trailing comma", line)
		}
		names = append(names, name)
	}
	if !slices.IsSorted(names) {
		t.Fatalf("Own is not in name order: %v", names)
	}
	if len(names) != len(Own.List()) {
		t.Fatalf("Own lists %d names but holds %d features", len(names), len(Own.List()))
	}
}
