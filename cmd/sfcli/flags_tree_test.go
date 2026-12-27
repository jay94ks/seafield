// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
)

// Every command's options go on one set with its ancestors' (the global
// --tenant, --context, ...); a command that registers one of those again
// panics with "flag redefined" the moment it is run.
func TestNoCommandRedefinesAnAncestorFlag(t *testing.T) {
	var walk func(path []string, chain []*cli.Command)
	walk = func(path []string, chain []*cli.Command) {
		cmd := chain[len(chain)-1]
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: %v", strings.Join(path, " "), r)
				}
			}()
			fs := flag.NewFlagSet("", flag.ContinueOnError)
			for _, c := range chain {
				if c.Flags != nil && (c == cmd || !c.OwnFlags) {
					c.Flags(fs)
				}
			}
		}()
		for _, sub := range cmd.Sub {
			walk(append(slices.Clone(path), sub.Name), append(slices.Clone(chain), sub))
		}
	}
	root := newRoot(&globals{})
	walk([]string{root.Name}, []*cli.Command{root})
}
