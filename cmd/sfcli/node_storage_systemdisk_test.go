// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
)

func TestOnSystemDiskIgnoresTheRootMount(t *testing.T) {
	mounts := []string{"/", "/mnt/media", "/srv/sfc/data1"}
	for path, want := range map[string]bool{
		"/srv/sfc/x":         true,
		"/mnt/media":         false,
		"/mnt/media/sfc":     false,
		"/mnt/media2/x":      true, // a name prefix is not a mount
		"/srv/sfc/data1/sub": false,
		"/home/data":         true,
	} {
		if got := onSystemDisk(path, mounts); got != want {
			t.Errorf("%s: %v want %v", path, got, want)
		}
	}
}

// Incident #1905 (system-disk warning on node storage add): the prompt flow.
func TestSystemDiskGatePromptFlow(t *testing.T) {
	mounts := func() ([]string, bool) { return []string{"/", "/mnt/media"}, true }
	unknown := func() ([]string, bool) { return nil, false }
	never := func() ([]string, bool) {
		t.Fatal("mounts read although --allow-system-disk was given")
		return nil, false
	}
	type tc struct {
		name    string
		p       cli.Prompter
		path    string
		allow   bool
		mounts  func() ([]string, bool)
		wantErr string // substring; "" is success
		warned  bool
		asked   bool
	}
	in := func(answer string) *strings.Reader { return strings.NewReader(answer) }
	for _, c := range []tc{
		{name: "not on the system disk", p: cli.Prompter{Interactive: true, In: in("n\n")}, path: "/mnt/media/sfc", mounts: mounts},
		{name: "mounts unreadable guesses nothing", p: cli.Prompter{Interactive: true, In: in("n\n")}, path: "/srv/x", mounts: unknown},
		{name: "allow flag skips the check", p: cli.Prompter{}, path: "/srv/x", allow: true, mounts: never},
		{name: "no terminal refuses and names the flag", p: cli.Prompter{}, path: "/srv/x", mounts: mounts, wantErr: "--allow-system-disk"},
		{name: "no-input refuses", p: cli.Prompter{Interactive: true, NoInput: true, In: in("y\n")}, path: "/srv/x", mounts: mounts, wantErr: "--allow-system-disk"},
		{name: "yes flag goes ahead after the warning", p: cli.Prompter{Yes: true}, path: "/srv/x", mounts: mounts, warned: true},
		{name: "terminal answers yes", p: cli.Prompter{Interactive: true, In: in("y\n")}, path: "/srv/x", mounts: mounts, warned: true, asked: true},
		{name: "terminal answers no", p: cli.Prompter{Interactive: true, In: in("n\n")}, path: "/srv/x", mounts: mounts, wantErr: cli.ErrDeclined.Error(), warned: true, asked: true},
	} {
		var out bytes.Buffer
		c.p.Out = &out
		err := systemDiskGate(&out, c.p, "node-a", c.path, c.allow, c.mounts)
		if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: error %v, want %q", c.name, err, c.wantErr)
		}
		if got := strings.Contains(out.String(), "system disk of node node-a"); got != c.warned {
			t.Errorf("%s: warning printed %v, want %v", c.name, got, c.warned)
		}
		if got := strings.Contains(out.String(), "Go ahead?"); got != c.asked {
			t.Errorf("%s: asked %v, want %v", c.name, got, c.asked)
		}
	}
}
