// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Every control book of the old cluster has a disposition: carried by a kind,
// dropped for a reason, or named as not carried. The books are read out of the
// source: every string literal that starts with "control/", in any package,
// names its book (a constant, a prefix, a key built in a function), so a new
// book fails here until someone decides what the export does with it.
func TestEveryControlBookHasADisposition(t *testing.T) {
	var found []string
	dirs, _ := filepath.Glob("../*")
	nested, _ := filepath.Glob("../*/*")
	deeper, _ := filepath.Glob("../*/*/*")
	for _, dir := range append(append(dirs, nested...), deeper...) {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			tree, err := parser.ParseFile(token.NewFileSet(), f, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(tree, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil || !strings.HasPrefix(v, "control/") || BookOf(v) == "" {
					return true
				}
				found = append(found, BookOf(v)+"\t"+f)
				return true
			})
		}
	}
	if len(found) < 30 {
		t.Fatalf("found only %d book keys: the scan lost them", len(found))
	}
	seen := map[string]bool{}
	for _, row := range found {
		book, file, _ := strings.Cut(row, "\t")
		if seen[book] {
			continue
		}
		seen[book] = true
		d, ok := Books[book]
		if !ok {
			t.Errorf("book %s (named in %s) has no disposition in exportbundle.Books", book, file)
			continue
		}
		if d.Kind == "" && d.Dropped == "" && d.NotCarried == "" {
			t.Errorf("book %s has an empty disposition", book)
		}
		if d.Kind != "" && !contains(Kinds, d.Kind) {
			t.Errorf("book %s names the unknown kind %s", book, d.Kind)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
