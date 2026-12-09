// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
)

// Every 'sfcli ...' a message, hint or help text names must be a command
// this sfcli has. A renamed or missing command would send a person to an
// unknown command right when something went wrong.
func TestHintsNameExistingCommands(t *testing.T) {
	root := newRoot(&globals{})
	word := regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	// A quoted mention ('sfcli app show', "sfcli ...", or in backticks) is
	// a command line; prose such as "sfcli never stores it" is not quoted.
	mention := regexp.MustCompile("['\"`]sfcli((?: [a-z][a-z0-9-]*)+)")
	// Words main.go runs before the command tree.
	outside := map[string]bool{"identity": true, "wallet": true, "compose": true, "manage": true, "server-version": true, "service-call": true, "version": true}
	check := func(path string, line int, words []string) {
		if outside[words[0]] {
			return
		}
		cur := root
		for i, w := range words {
			var next *cli.Command
			for _, s := range cur.Sub {
				if s.Name == w {
					next = s
				}
			}
			if next != nil {
				cur = next
				continue
			}
			if i == 0 || len(cur.Sub) > 0 && cur.Run == nil && word.MatchString(w) {
				t.Errorf("%s:%d: 'sfcli %s' is not a command", path, line, strings.Join(words[:i+1], " "))
			}
			return
		}
	}
	for _, dir := range []string{".", "../../internal"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasPrefix(d.Name(), "fake") {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for n, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") {
					continue
				}
				for _, m := range mention.FindAllStringSubmatch(line, -1) {
					check(path, n+1, strings.Fields(m[1]))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
