// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"bytes"
	"flag"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
)

func TestGroupThatRunsKeepsItsOptionsFromItsCommands(t *testing.T) {
	var group, leaf, got string
	root := &cli.Command{Name: "tool", Sub: []*cli.Command{{
		Name:     "build",
		OwnFlags: true,
		Flags:    func(fs *flag.FlagSet) { fs.StringVar(&group, "id", "", "") },
		Run: func(_ *cli.Context, args []string) error {
			got = "build " + strings.Join(args, " ") + " " + group
			return nil
		},
		Sub: []*cli.Command{{
			Name:  "run",
			Flags: func(fs *flag.FlagSet) { fs.StringVar(&leaf, "id", "", "") },
			Run:   func(*cli.Context, []string) error { got = "run " + leaf; return nil },
		}, {
			Name: "show",
			Run:  func(*cli.Context, []string) error { got = "show"; return nil },
		}},
	}}}
	for args, want := range map[string]string{
		"build . --id a":   "build . a",
		"build --id a .":   "build . a",
		"build run --id b": "run b",
		"build show":       "show",
	} {
		var out bytes.Buffer
		got = ""
		if code := cli.Execute(root, strings.Fields(args), cli.Env{Out: &out, Err: &out}); code != 0 || got != want {
			t.Fatal(args, code, got, out.String())
		}
	}
	var out bytes.Buffer
	if code := cli.Execute(root, strings.Fields("build show --id a"), cli.Env{Out: &out, Err: &out}); code != 2 {
		t.Fatal("a command took an option of its group's own run", code, out.String())
	}
}
