// SPDX-License-Identifier: Apache-2.0

package control

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/eventlog"
)

// TestEmittedEventKindsAndScopes reads every emit call of the books' event
// hooks. ProjectEvents drops all of a command's events when one is invalid
// and the node records the loss as an event-source-gap, so a kind missing
// from eventlog.ValidKind or a tenant name passed as the scope turns every
// such change into a collection gap (lab 2026-11-30).
func TestEmittedEventKindsAndScopes(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	scopes := map[string]bool{"cluster": true, "node": true, "tenant": true, "app": true}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 4 {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "emit" {
				return true
			}
			at := fset.Position(call.Pos())
			if lit, ok := call.Args[0].(*ast.BasicLit); ok {
				kind, _ := strconv.Unquote(lit.Value)
				if !eventlog.ValidKind(kind) {
					t.Errorf("%s: kind %q is not in eventlog.ValidKind", at, kind)
				}
			}
			switch arg := call.Args[1].(type) {
			case *ast.BasicLit:
				scope, _ := strconv.Unquote(arg.Value)
				if !scopes[scope] {
					t.Errorf("%s: scope %q is not cluster, node, tenant or app", at, scope)
				}
			case *ast.Ident:
				if arg.Name != "scope" {
					t.Errorf("%s: scope is %s; pass a literal scope or a variable named scope", at, arg.Name)
				}
			default:
				t.Errorf("%s: scope is an expression; pass a literal scope or a variable named scope", at)
			}
			return true
		})
	}
}
