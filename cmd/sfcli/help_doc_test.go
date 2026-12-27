// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
)

// docs/reference/cli is generated from the help that sfcli prints, so the
// reference cannot drift from the program.
const helpDocDir = "../../docs/reference/cli"

// Commands answered outside the command tree (newRoot). "compose" is going
// away and is not documented.
var helpOutsideTree = []string{"manage", "server-version", "service-call", "wallet"}

func helpText(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if code := run(append(args, "--help"), &out, &out); code != 0 {
		t.Fatalf("sfcli %s --help: exit %d: %s", strings.Join(args, " "), code, out.String())
	}
	// Where the agent guide was found depends on the machine.
	lines := slices.DeleteFunc(strings.Split(out.String(), "\n"), func(l string) bool {
		return strings.HasPrefix(l, "AI agents:")
	})
	text := strings.Join(lines, "\n")
	for strings.Contains(text, "\n\n\n") {
		text = strings.ReplaceAll(text, "\n\n\n", "\n\n")
	}
	return strings.TrimRight(text, "\n")
}

// The global options are the same for every command of a group, so only the
// group's own section keeps them.
var helpGlobalOptions = regexp.MustCompile(`\nGlobal options:\n(  [^\n]*(\n|$))+`)

// Pages larger than this are split into one page per subcommand.
const helpPageLimit = 36_000

func helpSection(path []string, text string) string {
	return "## sfcli " + strings.Join(path, " ") + "\n\n```text\n" + text + "\n```\n"
}

// helpBelow is the help of every command under c.
func helpBelow(t *testing.T, c *cli.Command, path []string) string {
	t.Helper()
	b := ""
	for _, sub := range c.Sub {
		p := append(slices.Clone(path), sub.Name)
		text := strings.TrimRight(helpGlobalOptions.ReplaceAllString(helpText(t, p...)+"\n", ""), "\n")
		b += "\n" + helpSection(p, text) + helpBelow(t, sub, p)
	}
	return b
}

// addHelpPage writes the page of one command, or a page for the command and
// one for each subcommand when it would be too large.
func addHelpPage(t *testing.T, pages map[string]string, c *cli.Command, path []string) {
	t.Helper()
	name, title := strings.Join(path, "-")+".md", "sfcli "+strings.Join(path, " ")
	head := helpHeader + "# " + title + "\n\n" + helpSection(path, helpText(t, path...))
	page := head + helpBelow(t, c, path)
	if len(page) > helpPageLimit && len(c.Sub) > 0 {
		page = head + "\n"
		for _, sub := range c.Sub {
			p := append(slices.Clone(path), sub.Name)
			addHelpPage(t, pages, sub, p)
			page += "- [sfcli " + strings.Join(p, " ") + "](" + strings.Join(p, "-") + ".md)\n"
		}
	}
	pages[name] = page
}

const helpHeader = "<!-- Generated from the sfcli help. Do not edit: run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/ -->\n\n"

func TestHelpDocsMatchCommandHelp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	commands := map[string]*cli.Command{}
	for _, c := range newRoot(&globals{}).Sub {
		commands[c.Name] = c
	}
	for _, name := range helpOutsideTree {
		commands[name] = &cli.Command{Name: name}
	}

	var index strings.Builder
	index.WriteString(helpHeader + "# sfcli command reference\n\n- [sfcli](sfcli.md): global options and the command list\n")
	want := map[string]string{"sfcli.md": helpHeader + "# sfcli\n\n```text\n" + helpText(t) + "\n```\n"}
	for _, name := range slices.Sorted(maps.Keys(commands)) {
		c := commands[name]
		addHelpPage(t, want, c, []string{name})
		index.WriteString("- [sfcli " + name + "](" + name + ".md)")
		if c.Short != "" {
			index.WriteString(": " + c.Short)
		}
		index.WriteString("\n")
	}
	want["README.md"] = index.String()

	if os.Getenv("SFC_WRITE_DOCS") == "1" {
		if err := os.RemoveAll(helpDocDir); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(helpDocDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, text := range want {
			if err := os.WriteFile(filepath.Join(helpDocDir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	files, err := os.ReadDir(helpDocDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if _, ok := want[f.Name()]; !ok {
			t.Errorf("%s/%s has no matching command", helpDocDir, f.Name())
		}
	}
	for name, text := range want {
		got, err := os.ReadFile(filepath.Join(helpDocDir, name))
		if err != nil || string(got) != text {
			t.Errorf("%s/%s differs from the command help; run SFC_WRITE_DOCS=1 go test -run TestHelpDocs ./cmd/sfcli/", helpDocDir, name)
		}
	}
}
